package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/config"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/folderpicker"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/googledrive"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/local"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/onedrive"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rules"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

func newAuthTestServer(t *testing.T, frontendOrigin, redirectURI string, mockOAuth *httptest.Server) (*Server, *storage.Manager) {
	t.Helper()
	defs := []storage.ProviderDefinition{
		local.Definition(storage.ProviderInfo{
			ProviderType: "local",
			Locations:    []string{"root", "path", "id"},
			CanRename:    true,
			BrowserAuth:  false,
			LocalPicker:  true,
		}),
		onedrive.Definition(storage.ProviderInfo{
			ProviderType: "onedrive",
			Locations:    []string{"root", "id"},
			CanRename:    true,
			BrowserAuth:  true,
		}, onedrive.DefinitionOptions{
			RedirectURI:  redirectURI,
			AuthorizeURL: mockOAuth.URL + "/authorize",
			TokenURL:     mockOAuth.URL + "/token",
			GraphMeURL:   mockOAuth.URL + "/me",
			GraphRoot:    mockOAuth.URL + "/v1.0",
			HTTPClient:   mockOAuth.Client(),
		}),
		googledrive.Definition(storage.ProviderInfo{
			ProviderType: "google_drive",
			Locations:    []string{"root", "id"},
			CanRename:    true,
			BrowserAuth:  true,
		}, googledrive.DefinitionOptions{
			RedirectURI:  redirectURI,
			AuthorizeURL: mockOAuth.URL + "/google/authorize",
			TokenURL:     mockOAuth.URL + "/google/token",
			AboutURL:     mockOAuth.URL + "/google/about",
			DriveRoot:    mockOAuth.URL + "/drive/v3",
			BatchURL:     mockOAuth.URL + "/batch/drive/v3",
			HTTPClient:   mockOAuth.Client(),
		}),
	}
	reg, err := storage.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	ruleReg, err := rules.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	logger := logging.New(io.Discard, false)
	dirCache := directory.NewCache(config.CacheSettings{}, directory.CacheOptions{Logger: logger})
	previews := rename.NewPreviewStore(rename.StoreOptions{})
	mgr, err := storage.Bootstrap(reg, statefile.New(filepath.Join(tmp, "settings.json"), logger), filepath.Join(tmp, "files"), storage.ManagerOptions{
		CacheInvalidator: dirCache,
		OnReset:          previews.Clear,
		Logger:           logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	dirs := directory.NewService(mgr, dirCache, directory.ServiceOptions{Logger: logger})
	previewSvc := rename.NewPreviewService(mgr, dirs, rename.RegistryEngine{Registry: ruleReg}, previews, rename.ServiceOptions{Logger: logger})
	executeSvc := rename.NewExecuteService(mgr, dirs, previews, previewSvc, rename.ExecuteOptions{Logger: logger})
	singleSvc := rename.NewSingleRenameService(mgr, dirs, rename.SingleOptions{Logger: logger})
	picker := folderpicker.NewService(mgr, filepath.Join(tmp, "files"), nil)
	srv := New(frontendOrigin, mgr, dirs, ruleReg, picker, RenameServices{
		Store:   previews,
		Preview: previewSvc,
		Execute: executeSvc,
		Single:  singleSvc,
	}, logger, WithRedirectURI(redirectURI))
	return srv, mgr
}

func TestOAuthHTTPEndpointsAndCallbackHTML(t *testing.T) {
	mockOAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"fixture-access","refresh_token":"fixture-refresh","expires_in":3600}`))
		case "/me":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"graph-acc-1","displayName":"Demo User","mail":"demo@example.com"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockOAuth.Close()

	const redirectURI = "http://localhost:8000/auth/storage/callback"
	srv, mgr := newAuthTestServer(t, origin, redirectURI, mockOAuth)
	defer func() { _ = mgr.Close(context.Background()) }()

	// Local storage does not use browser auth -> 422 VALIDATION_ERROR.
	res := send(srv, "GET", "/storages/default-local/auth/status", "", nil)
	if res.Code != 422 || !strings.Contains(res.Body.String(), string(fault.Validation)) {
		t.Fatalf("local auth status: %d %s", res.Code, res.Body)
	}

	// Create unconfigured OneDrive connection.
	unconfigured, err := mgr.Create(storage.CreateRequest{
		ProviderType: "onedrive", Name: "Unconfigured", Config: map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	res = send(srv, "GET", "/api/storages/"+unconfigured.StorageID+"/auth/status", "", nil)
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"configured":false`) || !strings.Contains(res.Body.String(), `"connected":false`) {
		t.Fatalf("unconfigured status: %d %s", res.Code, res.Body)
	}
	res = send(srv, "POST", "/api/storages/"+unconfigured.StorageID+"/auth/start", "", nil)
	if res.Code != 422 {
		t.Fatalf("start without client_id should return 422: %d %s", res.Code, res.Body)
	}

	// Create configured OneDrive connection and complete OAuth via /auth/storage/callback.
	conn, err := mgr.Create(storage.CreateRequest{
		ProviderType: "onedrive", Name: "Personal", Config: map[string]any{"client_id": "app-123"},
	})
	if err != nil {
		t.Fatal(err)
	}

	res = send(srv, "POST", "/api/storages/"+conn.StorageID+"/auth/start", "", nil)
	if res.Code != 200 {
		t.Fatalf("auth start failed: %d %s", res.Code, res.Body)
	}
	var startBody map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &startBody); err != nil {
		t.Fatal(err)
	}
	if len(startBody) != 2 || startBody["redirect_uri"] != redirectURI {
		t.Fatalf("unexpected auth start shape (must not expose state key): %v", startBody)
	}
	authURL, _ := url.Parse(startBody["authorization_url"].(string))
	state := authURL.Query().Get("state")
	if state == "" {
		t.Fatal("missing state in authorization_url")
	}

	// Complete callback -> HTTP 200 HTML with postMessage payload and exact frontend origin.
	cbRes := send(srv, "GET", "/auth/storage/callback?code=fixture-code&state="+url.QueryEscape(state), "", nil)
	if cbRes.Code != 200 || cbRes.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("callback failed: %d %v %s", cbRes.Code, cbRes.Header(), cbRes.Body)
	}
	body := cbRes.Body.String()
	if !strings.Contains(body, `"type":"storage-auth"`) ||
		!strings.Contains(body, `"storage_id":"`+conn.StorageID+`"`) ||
		!strings.Contains(body, `"status":"connected"`) ||
		!strings.Contains(body, `"error_code":null`) ||
		!strings.Contains(body, `"details":{}`) ||
		!strings.Contains(body, `,"http://localhost:5173")`) ||
		strings.Contains(body, "fixture-access") ||
		strings.Contains(body, "fixture-refresh") {
		t.Fatalf("unexpected callback HTML: %s", body)
	}

	// Auth status reflects connected account without exposing tokens.
	stRes := send(srv, "GET", "/storages/"+conn.StorageID+"/auth/status", "", nil)
	if stRes.Code != 200 || !strings.Contains(stRes.Body.String(), `"connected":true`) ||
		!strings.Contains(stRes.Body.String(), `"account_id":"graph-acc-1"`) ||
		strings.Contains(stRes.Body.String(), "fixture-refresh") {
		t.Fatalf("unexpected connected status: %d %s", stRes.Code, stRes.Body)
	}

	// Replaying consumed state returns HTTP 400 HTML with null storage_id and AUTHENTICATION_ERROR.
	replay := send(srv, "GET", "/api/auth/storage/callback?code=fixture-code&state="+url.QueryEscape(state), "", nil)
	if replay.Code != 400 || !strings.Contains(replay.Body.String(), `"storage_id":null`) ||
		!strings.Contains(replay.Body.String(), `"error_code":"AUTHENTICATION_ERROR"`) {
		t.Fatalf("replayed callback unexpected: %d %s", replay.Code, replay.Body)
	}

	// Provider error query parameter fails cleanly with HTTP 400.
	startRes2 := send(srv, "POST", "/storages/"+conn.StorageID+"/auth/start", "", nil)
	var start2 authStartResponse
	_ = json.Unmarshal(startRes2.Body.Bytes(), &start2)
	u2, _ := url.Parse(start2.AuthorizationURL)
	cancelled := send(srv, "GET", "/auth/storage/callback?error=access_denied&state="+url.QueryEscape(u2.Query().Get("state")), "", nil)
	if cancelled.Code != 400 || !strings.Contains(cancelled.Body.String(), `"error_code":"AUTHENTICATION_ERROR"`) {
		t.Fatalf("cancelled callback unexpected: %d %s", cancelled.Code, cancelled.Body)
	}

	// Busy connection blocks disconnect with 409 STORAGE_BUSY.
	rev, _ := mgr.Revision(conn.StorageID)
	guard, err := mgr.AcquireExecution(conn.StorageID, rev)
	if err != nil {
		t.Fatal(err)
	}
	busyDisc := send(srv, "DELETE", "/storages/"+conn.StorageID+"/auth/session", "", nil)
	guard.Release()
	if busyDisc.Code != 409 || !strings.Contains(busyDisc.Body.String(), string(fault.StorageBusy)) {
		t.Fatalf("busy disconnect unexpected: %d %s", busyDisc.Code, busyDisc.Body)
	}

	// Idle disconnect returns 204 and clears connected state while preserving client_id.
	disc := send(srv, "DELETE", "/api/storages/"+conn.StorageID+"/auth/session", "", nil)
	if disc.Code != 204 || disc.Body.Len() != 0 {
		t.Fatalf("disconnect unexpected: %d %s", disc.Code, disc.Body)
	}
	afterDisc := send(srv, "GET", "/storages/"+conn.StorageID+"/auth/status", "", nil)
	if afterDisc.Code != 200 || !strings.Contains(afterDisc.Body.String(), `"configured":true`) ||
		!strings.Contains(afterDisc.Body.String(), `"connected":false`) {
		t.Fatalf("status after disconnect unexpected: %d %s", afterDisc.Code, afterDisc.Body)
	}
}

func TestAuthCallbackEscapesHTMLInScriptPayload(t *testing.T) {
	mockOAuth := httptest.NewServer(http.NotFoundHandler())
	defer mockOAuth.Close()

	srv, mgr := newAuthTestServer(t, "http://localhost:5173/</script>", "http://localhost:8000/auth/storage/callback", mockOAuth)
	defer func() { _ = mgr.Close(context.Background()) }()

	res := send(srv, "GET", "/auth/storage/callback?error=access_denied", "", nil)
	if res.Code != 400 {
		t.Fatalf("expected 400, got %d", res.Code)
	}
	body := res.Body.String()
	// Script data must escape '<' so an origin or error payload can never close the <script> tag.
	if strings.Contains(body, `http://localhost:5173/</script>`) || !strings.Contains(body, `\u003c/script\u003e`) {
		t.Fatalf("expected escaped script tag in callback HTML: %s", body)
	}
}

func TestGoogleDriveHTTPOAuthSecretIsolationAndRenameFlow(t *testing.T) {
	const secret = "fixture-client-secret"
	var nameMu sync.Mutex
	fileName := "old.txt"
	getName := func() string {
		nameMu.Lock()
		defer nameMu.Unlock()
		return fileName
	}
	setName := func(v string) {
		nameMu.Lock()
		fileName = v
		nameMu.Unlock()
	}

	mockGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/google/token":
			_, _ = w.Write([]byte(`{"access_token":"fixture-access","refresh_token":"fixture-refresh","expires_in":3600,"scope":"https://www.googleapis.com/auth/drive.metadata"}`))
		case "/google/about":
			_, _ = w.Write([]byte(`{"user":{"permissionId":"google-acc-1","displayName":"Drive User","emailAddress":"drive@example.com"}}`))
		case "/drive/v3/files/root", "/drive/v3/files/root-id":
			_, _ = w.Write([]byte(`{"id":"root-id","name":"My Drive","mimeType":"application/vnd.google-apps.folder","parents":[],"trashed":false,"capabilities":{"canRename":false,"canListChildren":true}}`))
		case "/drive/v3/files":
			_, _ = w.Write([]byte(`{"kind":"drive#fileList","files":[{"id":"file-1","name":"` + getName() + `","mimeType":"text/plain","parents":["root-id"],"trashed":false,"capabilities":{"canRename":true}}]}`))
		case "/drive/v3/files/file-1":
			if r.Method == http.MethodPatch {
				setName("new.txt")
			}
			_, _ = w.Write([]byte(`{"id":"file-1","name":"` + getName() + `","mimeType":"text/plain","parents":["root-id"],"trashed":false,"modifiedTime":"2026-10-18T02:00:00Z","capabilities":{"canRename":true}}`))
		case "/batch/drive/v3":
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "PATCH ") {
				setName("new.txt")
			}
			w.Header().Set("Content-Type", "multipart/mixed; boundary=google-batch")
			_, _ = w.Write([]byte(
				"--google-batch\r\nContent-Type: application/http\r\nContent-ID: <response-0>\r\n\r\n" +
					"HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n\r\n" +
					`{"id":"file-1","name":"` + getName() + `","mimeType":"text/plain","parents":["root-id"],"trashed":false,"modifiedTime":"2026-10-18T02:00:00Z","capabilities":{"canRename":true}}` + "\r\n" +
					"--google-batch--\r\n",
			))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockGoogle.Close()

	const redirectURI = "http://localhost:8000/auth/storage/callback"
	srv, mgr := newAuthTestServer(t, origin, redirectURI, mockGoogle)
	defer func() { _ = mgr.Close(context.Background()) }()

	// Create Google Drive connection with client_secret; secret must never appear in responses.
	createRes := send(srv, "POST", "/storages", `{"provider_type":"google_drive","name":"Google","config":{"client_id":"gd-client"},"client_secret":"`+secret+`"}`, nil)
	if createRes.Code != 201 || strings.Contains(createRes.Body.String(), secret) || strings.Contains(createRes.Body.String(), `"credentials"`) {
		t.Fatalf("unexpected create response: %d %s", createRes.Code, createRes.Body)
	}
	var created storage.StorageInfo
	if err := json.Unmarshal(createRes.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !created.HasClientSecret || created.Config["client_id"] != "gd-client" {
		t.Fatalf("unexpected created info: %+v", created)
	}
	if listRes := send(srv, "GET", "/storages", "", nil); strings.Contains(listRes.Body.String(), secret) {
		t.Fatal("GET /storages leaked client_secret")
	}

	// Secret-bearing invalid payloads must return 422 without echoing secret text.
	invalidPayloads := []string{
		`{"provider_type":"google_drive","name":"Google","config":{"client_id":"gd-client"},"client_secret":{"unexpected":"` + secret + `"}}`,
		`{"provider_type":"google_drive","name":[],"config":{"client_id":"gd-client"},"client_secret":" ` + secret + ` "}`,
		`{"provider_type":"google_drive","name":"Google","config":{"client_id":"gd-client"},"credentials":{"refresh_token":"` + secret + `"}}`,
		`{"provider_type":"google_drive","name":"Google","config":{"client_id":"gd-client"},"client_secret":" "}`,
		`{"provider_type":"google_drive","name":"Google","config":{"client_id":"gd-client","client_secret":"` + secret + `"}}`,
	}
	for _, payload := range invalidPayloads {
		res := send(srv, "POST", "/storages", payload, nil)
		if res.Code != 422 || strings.Contains(res.Body.String(), secret) {
			t.Fatalf("invalid payload response leaked secret or wrong status: %d %s", res.Code, res.Body)
		}
	}

	// Disconnected Google Drive rejects directory list and preview with 401.
	if res := send(srv, "POST", "/storages/"+created.StorageID+"/files/list", `{}`, nil); res.Code != 401 {
		t.Fatalf("disconnected list expected 401, got %d %s", res.Code, res.Body)
	}
	if res := send(srv, "POST", "/storages/"+created.StorageID+"/rename/preview", `{"file_ids":["file-1"]}`, nil); res.Code != 401 {
		t.Fatalf("disconnected preview expected 401, got %d %s", res.Code, res.Body)
	}

	// Start OAuth and complete callback without exposing secret or tokens.
	startRes := send(srv, "POST", "/storages/"+created.StorageID+"/auth/start", "", nil)
	if startRes.Code != 200 || strings.Contains(startRes.Body.String(), secret) {
		t.Fatalf("google auth start failed: %d %s", startRes.Code, startRes.Body)
	}
	var startBody authStartResponse
	_ = json.Unmarshal(startRes.Body.Bytes(), &startBody)
	parsedAuthURL, _ := url.Parse(startBody.AuthorizationURL)
	state := parsedAuthURL.Query().Get("state")

	cbRes := send(srv, "GET", "/auth/storage/callback?code=fixture-code&state="+url.QueryEscape(state), "", nil)
	if cbRes.Code != 200 || strings.Contains(cbRes.Body.String(), secret) || strings.Contains(cbRes.Body.String(), "fixture-access") {
		t.Fatalf("google callback failed: %d %s", cbRes.Code, cbRes.Body)
	}

	// List, preview, and execute rename through unified HTTP routes.
	listRes := send(srv, "POST", "/storages/"+created.StorageID+"/files/list", `{"location":{"kind":"root"}}`, nil)
	if listRes.Code != 200 || !strings.Contains(listRes.Body.String(), `"mime_type":"text/plain"`) {
		t.Fatalf("google files/list failed: %d %s", listRes.Code, listRes.Body)
	}
	prevRes := send(srv, "POST", "/storages/"+created.StorageID+"/rename/preview",
		`{"location":{"kind":"root"},"file_ids":["file-1"],"rules":[{"type":"replace","config":{"search":"old","replacement":"new"}}]}`, nil)
	if prevRes.Code != 200 || !strings.Contains(prevRes.Body.String(), `"valid":true`) {
		t.Fatalf("google rename/preview failed: %d %s", prevRes.Code, prevRes.Body)
	}
	var prevBody struct {
		PreviewID string `json:"preview_id"`
	}
	_ = json.Unmarshal(prevRes.Body.Bytes(), &prevBody)

	execRes := send(srv, "POST", "/rename/execute", `{"preview_id":"`+prevBody.PreviewID+`"}`, nil)
	if execRes.Code != 200 || !strings.Contains(execRes.Body.String(), `"status":"completed"`) {
		t.Fatalf("google rename/execute failed: %d %s", execRes.Code, execRes.Body)
	}
	progRes := send(srv, "GET", "/rename/progress/"+prevBody.PreviewID, "", nil)
	if progRes.Code != 200 || !strings.Contains(progRes.Body.String(), `"phase":"finished"`) {
		t.Fatalf("google rename/progress failed: %d %s", progRes.Code, progRes.Body)
	}

	// Disconnect removes refresh_token while keeping client_secret intact.
	if discRes := send(srv, "DELETE", "/storages/"+created.StorageID+"/auth/session", "", nil); discRes.Code != 204 {
		t.Fatalf("google disconnect failed: %d %s", discRes.Code, discRes.Body)
	}
	rec, err := mgr.Record(created.StorageID)
	if err != nil || rec.Credentials["client_secret"] != secret || rec.Credentials["refresh_token"] != "" {
		t.Fatalf("unexpected credentials after disconnect: %v %v", rec.Credentials, err)
	}
}
