package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/folderpicker"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

func TestStoragesCRUDAndSecretRedaction(t *testing.T) {
	s, mgr, _ := newTestServer(t, io.Discard, false)

	for _, base := range []string{"", "/api"} {
		res := send(s, "GET", base+"/storages", "", nil)
		var list []storage.StorageInfo
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &list) != nil || len(list) != 1 || list[0].StorageID != "default-local" {
			t.Fatalf("GET %s/storages: %d %s", base, res.Code, res.Body)
		}
		if strings.Contains(res.Body.String(), `"credentials"`) {
			t.Fatalf("credentials field leaked in list response: %s", res.Body)
		}
	}

	// Create Google Drive connection with client_secret.
	res := send(s, "POST", "/api/storages", `{"provider_type":"google_drive","name":"工作云盘","config":{},"client_secret":"  fixture-secret  "}`, nil)
	if res.Code != 201 {
		t.Fatalf("POST /api/storages: %d %s", res.Code, res.Body)
	}
	if strings.Contains(res.Body.String(), "fixture-secret") || strings.Contains(res.Body.String(), `"credentials"`) {
		t.Fatalf("secret leaked in create response: %s", res.Body)
	}
	var created storage.StorageInfo
	if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !created.HasClientSecret || created.Revision != 1 || created.Config["client_id"] != nil {
		t.Fatalf("unexpected created info: %+v", created)
	}

	// GET single connection on both root and /api.
	for _, base := range []string{"", "/api"} {
		got := send(s, "GET", base+"/storages/"+created.StorageID, "", nil)
		if got.Code != 200 || !strings.Contains(got.Body.String(), `"has_client_secret":true`) {
			t.Fatalf("GET %s/storages/%s: %d %s", base, created.StorageID, got.Code, got.Body)
		}
	}

	// Missing connection returns 404 NOT_FOUND with CONNECTION_NOT_FOUND.
	missing := send(s, "GET", "/storages/does-not-exist", "", nil)
	if missing.Code != 404 || !strings.Contains(missing.Body.String(), string(fault.NotFound)) ||
		!strings.Contains(missing.Body.String(), `"CONNECTION_NOT_FOUND"`) {
		t.Fatalf("missing storage: %d %s", missing.Code, missing.Body)
	}

	// PUT name-only preserves revision.
	renamed := send(s, "PUT", "/storages/"+created.StorageID, `{"name":"云盘重命名"}`, nil)
	if renamed.Code != 200 || !strings.Contains(renamed.Body.String(), `"revision":1`) {
		t.Fatalf("name-only update: %d %s", renamed.Code, renamed.Body)
	}

	// PUT rejects extra fields without echoing secrets.
	rejected := send(s, "PUT", "/storages/"+created.StorageID, `{"provider_type":"onedrive","client_secret":"top-secret-value"}`, nil)
	if rejected.Code != 422 || !strings.Contains(rejected.Body.String(), string(fault.RequestValidation)) ||
		strings.Contains(rejected.Body.String(), "top-secret-value") ||
		strings.Contains(rejected.Body.String(), `"input"`) ||
		strings.Contains(rejected.Body.String(), `"ctx"`) {
		t.Fatalf("expected sanitized 422 on extra field: %d %s", rejected.Code, rejected.Body)
	}

	// Busy connection returns 409 STORAGE_BUSY on PUT and DELETE.
	guard, err := mgr.AcquireExecution(created.StorageID, created.Revision)
	if err != nil {
		t.Fatal(err)
	}
	busyPut := send(s, "PUT", "/api/storages/"+created.StorageID, `{"name":"Busy"}`, nil)
	busyDel := send(s, "DELETE", "/api/storages/"+created.StorageID, "", nil)
	guard.Release()
	if busyPut.Code != 409 || !strings.Contains(busyPut.Body.String(), string(fault.StorageBusy)) {
		t.Fatalf("busy PUT: %d %s", busyPut.Code, busyPut.Body)
	}
	if busyDel.Code != 409 || !strings.Contains(busyDel.Body.String(), string(fault.StorageBusy)) {
		t.Fatalf("busy DELETE: %d %s", busyDel.Code, busyDel.Body)
	}

	// Default connection delete returns 422 DEFAULT_CONNECTION_DELETE_FORBIDDEN.
	defDel := send(s, "DELETE", "/storages/default-local", "", nil)
	if defDel.Code != 422 || !strings.Contains(defDel.Body.String(), `"DEFAULT_CONNECTION_DELETE_FORBIDDEN"`) {
		t.Fatalf("default-local DELETE: %d %s", defDel.Code, defDel.Body)
	}

	// Non-default DELETE returns 204 with empty body.
	del := send(s, "DELETE", "/api/storages/"+created.StorageID, "", nil)
	if del.Code != 204 || del.Body.Len() != 0 {
		t.Fatalf("DELETE: %d %q", del.Code, del.Body.String())
	}
}

func TestStoragesCreateValidationErrors(t *testing.T) {
	s, _, _ := newTestServer(t, io.Discard, false)

	// Client secret rejected for provider that doesn't accept it -> 422 VALIDATION_ERROR without echo.
	res := send(s, "POST", "/storages", `{"provider_type":"onedrive","name":"OD","config":{},"client_secret":"od-secret"}`, nil)
	if res.Code != 422 || !strings.Contains(res.Body.String(), string(fault.Validation)) ||
		strings.Contains(res.Body.String(), "od-secret") {
		t.Fatalf("onedrive client_secret: %d %s", res.Code, res.Body)
	}

	// Blank client_secret -> 422 REQUEST_VALIDATION_ERROR.
	res = send(s, "POST", "/storages", `{"provider_type":"google_drive","name":"GD","config":{},"client_secret":"   "}`, nil)
	if res.Code != 422 || !strings.Contains(res.Body.String(), string(fault.RequestValidation)) {
		t.Fatalf("blank client_secret: %d %s", res.Code, res.Body)
	}

	// Extra top-level field ("enabled") -> 422 REQUEST_VALIDATION_ERROR.
	res = send(s, "POST", "/storages", `{"provider_type":"onedrive","name":"Old","config":{},"enabled":true}`, nil)
	if res.Code != 422 || !strings.Contains(res.Body.String(), string(fault.RequestValidation)) {
		t.Fatalf("extra field: %d %s", res.Code, res.Body)
	}

	// Name > 20 runes -> 422 REQUEST_VALIDATION_ERROR.
	res = send(s, "POST", "/storages", `{"provider_type":"onedrive","name":"`+strings.Repeat("测", 21)+`","config":{}}`, nil)
	if res.Code != 422 || !strings.Contains(res.Body.String(), string(fault.RequestValidation)) {
		t.Fatalf("long name: %d %s", res.Code, res.Body)
	}
}

func TestAppSettingsPatchAndFactoryReset(t *testing.T) {
	mockOAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			_, _ = w.Write([]byte(`{"access_token":"fixture-access","refresh_token":"fixture-secret","expires_in":3600}`))
		case "/me":
			_, _ = w.Write([]byte(`{"id":"acc-1"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockOAuth.Close()

	s, mgr, stateFile := newAuthTestServerWithStatePath(t, origin, mockOAuth)
	defer func() { _ = mgr.Close(context.Background()) }()

	cloud, err := mgr.Create(storage.CreateRequest{
		ProviderType: "onedrive", Name: "Cloud", Config: map[string]any{"client_id": "app"},
	})
	if err != nil {
		t.Fatal(err)
	}
	started, err := mgr.StartAuthorization(cloud.StorageID, defaultRedirectURI)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.FinishAuthorization(t.Context(), "fixture-code", started.State, ""); err != nil {
		t.Fatal(err)
	}

	// GET /app-settings on both root and /api.
	for _, base := range []string{"", "/api"} {
		res := send(s, "GET", base+"/app-settings", "", nil)
		want := `{"preferences":{"language":"auto","theme":"system","compact_rule_editor":false,"cloud_default_locations":{}}}`
		if res.Code != 200 || res.Body.String() != want {
			t.Fatalf("GET %s/app-settings: %d %s", base, res.Code, res.Body)
		}
	}

	// Partial PATCH merges language, theme, compact_rule_editor, and cloud_default_locations.
	patchBody := `{"language":"zh-CN","theme":"dark","compact_rule_editor":true,"cloud_default_locations":{"` + cloud.StorageID + `":{"account_id":"acc-1","location":{"kind":"id","value":"folder-1"}}}}`
	patched := send(s, "PATCH", "/api/app-settings", patchBody, nil)
	if patched.Code != 200 || strings.Contains(patched.Body.String(), "fixture-secret") ||
		!strings.Contains(patched.Body.String(), `"language":"zh-CN"`) ||
		!strings.Contains(patched.Body.String(), `"folder-1"`) {
		t.Fatalf("PATCH /api/app-settings: %d %s", patched.Code, patched.Body)
	}

	// Null entry removes that connection's default location.
	cleared := send(s, "PATCH", "/app-settings", `{"cloud_default_locations":{"`+cloud.StorageID+`":null}}`, nil)
	if cleared.Code != 200 || !strings.Contains(cleared.Body.String(), `"cloud_default_locations":{}`) {
		t.Fatalf("clear default location: %d %s", cleared.Code, cleared.Body)
	}

	// Invalid language values reject with 422 without modifying disk.
	diskBefore, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`""`, `"en_US"`, `"en US"`, `"en/US"`, `"en-"`, `"e"`, `"en-` + strings.Repeat("a", 64) + `"`, `null`} {
		res := send(s, "PATCH", "/app-settings", `{"language":`+bad+`}`, nil)
		if res.Code != 422 || !strings.Contains(res.Body.String(), string(fault.RequestValidation)) {
			t.Fatalf("bad language %s: %d %s", bad, res.Code, res.Body)
		}
	}
	// Extra fields ("credentials", "rules") rejected with 422 without echoing values.
	badExtra := send(s, "PATCH", "/app-settings", `{"credentials":{"refresh_token":"leaked-secret"}}`, nil)
	if badExtra.Code != 422 || strings.Contains(badExtra.Body.String(), "leaked-secret") {
		t.Fatalf("extra credentials field: %d %s", badExtra.Code, badExtra.Body)
	}
	// Path traversal in location returns 422 VALIDATION_ERROR.
	badPath := send(s, "PATCH", "/app-settings", `{"cloud_default_locations":{"`+cloud.StorageID+`":{"account_id":"acc-1","location":{"kind":"path","value":"../secret"}}}}`, nil)
	if badPath.Code != 422 || !strings.Contains(badPath.Body.String(), string(fault.Validation)) {
		t.Fatalf("dotdot path location: %d %s", badPath.Code, badPath.Body)
	}
	diskAfter, err := os.ReadFile(stateFile)
	if err != nil || string(diskAfter) != string(diskBefore) {
		t.Fatal("invalid PATCH requests modified settings.json on disk")
	}

	// Busy connection rejects factory reset with 409 STORAGE_BUSY.
	guard, err := mgr.AcquireExecution("default-local", 1)
	if err != nil {
		t.Fatal(err)
	}
	busyReset := send(s, "POST", "/api/app-settings/factory-reset", "", nil)
	guard.Release()
	if busyReset.Code != 409 || !strings.Contains(busyReset.Body.String(), string(fault.StorageBusy)) ||
		strings.Contains(busyReset.Body.String(), "fixture-secret") {
		t.Fatalf("busy factory reset: %d %s", busyReset.Code, busyReset.Body)
	}

	// Factory reset restores defaults and removes credentials.
	resetRes := send(s, "POST", "/api/app-settings/factory-reset", "", nil)
	want := `{"preferences":{"language":"auto","theme":"system","compact_rule_editor":false,"cloud_default_locations":{}}}`
	if resetRes.Code != 200 || resetRes.Body.String() != want || strings.Contains(resetRes.Body.String(), "fixture-secret") {
		t.Fatalf("factory reset: %d %s", resetRes.Code, resetRes.Body)
	}
	rawDisk, err := os.ReadFile(stateFile)
	if err != nil || strings.Contains(string(rawDisk), "fixture-secret") {
		t.Fatal("secret survived factory reset on disk")
	}
}

func TestFolderPickerRoutes(t *testing.T) {
	chosenDraft := filepath.Join(t.TempDir(), "draft-only")
	chosenConn := t.TempDir()
	resolvedChosenConn, err := filepath.EvalSymlinks(chosenConn)
	if err != nil {
		t.Fatal(err)
	}

	var mode string
	s, mgr, stateFile, defaultRoot := newTestServerWithPicker(t, io.Discard, false, func(_ context.Context, _ string) (string, bool, error) {
		switch mode {
		case "draft-select":
			return chosenDraft, true, nil
		case "draft-cancel":
			return "", false, nil
		case "conn-select":
			return chosenConn, true, nil
		case "conn-cancel":
			return "", false, nil
		case "picker-fail":
			return "", false, &fault.Error{Code: fault.Provider, Message: "System folder picker failed"}
		default:
			return "", false, nil
		}
	})

	diskBefore, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}

	// Draft picker works on both root and /api without writing state or creating directories.
	for _, base := range []string{"", "/api"} {
		mode = "draft-select"
		res := send(s, "POST", base+"/local/folder-picker", "", nil)
		var out folderpicker.PickResponse
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &out) != nil || !out.Selected || out.RootPath != chosenDraft {
			t.Fatalf("POST %s/local/folder-picker (select): %d %s", base, res.Code, res.Body)
		}

		mode = "draft-cancel"
		res = send(s, "POST", base+"/local/folder-picker", "", nil)
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &out) != nil || out.Selected || out.RootPath != defaultRoot {
			t.Fatalf("POST %s/local/folder-picker (cancel): %d %s", base, res.Code, res.Body)
		}
	}
	diskAfterDraft, err := os.ReadFile(stateFile)
	if err != nil || string(diskAfterDraft) != string(diskBefore) {
		t.Fatal("draft folder picker modified settings.json")
	}
	if _, err := os.Stat(chosenDraft); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("draft folder picker created directory on disk")
	}

	// Connection pick updates root_path on both root and /api.
	mode = "conn-select"
	res := send(s, "POST", "/api/storages/default-local/local/pick", "", nil)
	var picked folderpicker.PickResponse
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &picked) != nil || !picked.Selected || picked.RootPath != resolvedChosenConn {
		t.Fatalf("POST /api/storages/default-local/local/pick: %d %s", res.Code, res.Body)
	}
	info, err := mgr.Info("default-local")
	if err != nil || info.Revision != 2 || info.Config["root_path"] != resolvedChosenConn {
		t.Fatalf("connection was not updated by pick: %+v %v", info, err)
	}

	// Cancel preserves current root_path.
	mode = "conn-cancel"
	res = send(s, "POST", "/storages/default-local/local/pick", "", nil)
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &picked) != nil || picked.Selected || picked.RootPath != resolvedChosenConn {
		t.Fatalf("cancel connection pick: %d %s", res.Code, res.Body)
	}

	// Picker failure maps to HTTP 502 PROVIDER_ERROR.
	mode = "picker-fail"
	res = send(s, "POST", "/api/local/folder-picker", "", nil)
	if res.Code != 502 || !strings.Contains(res.Body.String(), string(fault.Provider)) {
		t.Fatalf("expected 502 PROVIDER_ERROR, got %d %s", res.Code, res.Body)
	}

	// Busy connection maps to HTTP 409 STORAGE_BUSY.
	guard, err := mgr.AcquireExecution("default-local", info.Revision)
	if err != nil {
		t.Fatal(err)
	}
	busyRes := send(s, "POST", "/storages/default-local/local/pick", "", nil)
	guard.Release()
	if busyRes.Code != 409 || !strings.Contains(busyRes.Body.String(), string(fault.StorageBusy)) {
		t.Fatalf("expected 409 STORAGE_BUSY, got %d %s", busyRes.Code, busyRes.Body)
	}

	// Non-local provider maps to HTTP 422 VALIDATION_ERROR.
	cloud, err := mgr.Create(storage.CreateRequest{ProviderType: "onedrive", Name: "Cloud", Config: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	nonLocal := send(s, "POST", "/api/storages/"+cloud.StorageID+"/local/pick", "", nil)
	if nonLocal.Code != 422 || !strings.Contains(nonLocal.Body.String(), string(fault.Validation)) {
		t.Fatalf("expected 422 VALIDATION_ERROR, got %d %s", nonLocal.Code, nonLocal.Body)
	}

	// Wrong HTTP method returns 405 Method Not Allowed.
	wrongMethod := send(s, "GET", "/local/folder-picker", "", nil)
	if wrongMethod.Code != 405 || wrongMethod.Header().Get("Allow") != "POST" {
		t.Fatalf("expected 405 Allow: POST, got %d %v", wrongMethod.Code, wrongMethod.Header())
	}
}
