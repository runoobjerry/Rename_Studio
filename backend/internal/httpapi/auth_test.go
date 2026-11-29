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
	"testing"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/config"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/folderpicker"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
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
	picker := folderpicker.NewService(mgr, filepath.Join(tmp, "files"), nil)
	srv := New(frontendOrigin, mgr, dirs, ruleReg, picker, RenameServices{Store: previews}, logger, WithRedirectURI(redirectURI))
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
