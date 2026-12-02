package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/config"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/folderpicker"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rules"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const origin = "http://localhost:5173"
const testID = "e590f704-482c-47f4-bd78-6f964159cbcb"

func newTestServerWithPicker(t *testing.T, log io.Writer, debug bool, choose folderpicker.ChooseFunc) (*Server, *storage.Manager, string, string) {
	t.Helper()
	catalog, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}
	ruleRegistry, err := rules.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	localRoot := filepath.Join(tmp, "files")
	stateFile := filepath.Join(tmp, "settings.json")
	logger := logging.New(log, debug)
	dirCache := directory.NewCache(config.CacheSettings{}, directory.CacheOptions{Logger: logger})
	previews := rename.NewPreviewStore(rename.StoreOptions{})
	mgr, err := storage.Bootstrap(catalog, statefile.New(stateFile, logger), localRoot, storage.ManagerOptions{
		CacheInvalidator: dirCache,
		OnReset:          previews.Clear,
		Logger:           logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	if choose == nil {
		choose = func(context.Context, string) (string, bool, error) {
			return "", false, nil
		}
	}
	directories := directory.NewService(mgr, dirCache, directory.ServiceOptions{Logger: logger})
	previewSvc := rename.NewPreviewService(mgr, directories, ruleRegistry, previews, rename.ServiceOptions{Logger: logger})
	writes := scheduler.New(nil)
	executeSvc := rename.NewExecuteService(mgr, directories, previews, previewSvc, writes, rename.ExecuteOptions{Logger: logger})
	singleSvc := rename.NewSingleRenameService(mgr, directories, writes, rename.SingleOptions{Logger: logger})
	picker := folderpicker.NewService(mgr, localRoot, choose)
	renameDeps := RenameServices{
		Store:   previews,
		Preview: previewSvc,
		Execute: executeSvc,
		Single:  singleSvc,
	}
	return New(origin, mgr, directories, ruleRegistry, picker, renameDeps, logger), mgr, stateFile, localRoot
}

func newTestServer(t *testing.T, log io.Writer, debug bool) (*Server, *storage.Manager, string) {
	t.Helper()
	s, mgr, stateFile, _ := newTestServerWithPicker(t, log, debug, nil)
	return s, mgr, stateFile
}

func newServer(t *testing.T, log io.Writer, debug bool) *Server {
	t.Helper()
	s, _, _ := newTestServer(t, log, debug)
	return s
}

func send(s http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	return w
}

func TestBasicRoutes(t *testing.T) {
	s := newServer(t, io.Discard, false)
	for _, base := range []string{"", "/api"} {
		res := send(s, "GET", base+"/health?ignored=true", "", map[string]string{"X-Request-ID": strings.ToUpper(testID)})
		if res.Code != 200 || res.Body.String() != `{"status":"ok"}` || res.Header().Get("Content-Type") != "application/json" || res.Header().Get("X-Request-ID") != testID {
			t.Fatalf("unexpected health response: %v %s", res.Result(), res.Body)
		}
		res = send(s, "GET", base+"/storage-providers", "", nil)
		var list []map[string]json.RawMessage
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &list) != nil || len(list) != 3 {
			t.Fatalf("unexpected providers: %d %s", res.Code, res.Body)
		}
		for i, kind := range []string{"local", "onedrive", "google_drive"} {
			if len(list[i]) != 9 || string(list[i]["provider_type"]) != fmt.Sprintf("%q", kind) {
				t.Fatalf("provider %d: %s", i, res.Body)
			}
		}
		if string(list[0]["browser_navigation"]) != "null" || string(list[1]["browser_auth"]) != "true" {
			t.Fatalf("provider capabilities: %s", res.Body)
		}
		for _, method := range []string{"POST", "HEAD", "OPTIONS"} {
			res := send(s, method, base+"/health", "", nil)
			if res.Code != 405 || res.Header().Get("Allow") != "GET" ||
				(method == "HEAD" && res.Body.Len() != 0) ||
				(method != "HEAD" && res.Body.String() != `{"detail":"Method Not Allowed"}`) {
				t.Fatalf("wrong method %s: %d %q", method, res.Code, res.Body.String())
			}
		}
		res = send(s, "GET", base+"/health/?x=1", "", nil)
		if res.Code != 307 || res.Header().Get("Location") != "http://example.com"+base+"/health?x=1" {
			t.Fatalf("trailing slash: %d %v", res.Code, res.Header())
		}
		res = send(s, "POST", base+"/rename/preview", "{}", nil)
		if res.Code != 404 || res.Body.String() != `{"detail":"Not Found"}` {
			t.Fatalf("removed route: %d %s", res.Code, res.Body)
		}
	}
}

func TestRulesMetadata(t *testing.T) {
	s := newServer(t, io.Discard, false)
	var canonical string
	for _, path := range []string{"/rules", "/api/rules"} {
		res := send(s, "GET", path, "", nil)
		var definitions []rules.Definition
		if res.Code != 200 || res.Header().Get("Content-Type") != "application/json" || json.Unmarshal(res.Body.Bytes(), &definitions) != nil {
			t.Fatalf("GET %s: %d %s", path, res.Code, res.Body)
		}
		expected := []string{"padding", "replace", "remove", "insert", "delete", "case", "serialize", "user_input"}
		var kinds []string
		for _, d := range definitions {
			kinds = append(kinds, d.Type)
		}
		if !reflect.DeepEqual(kinds, expected) || !bytes.Contains(definitions[0].ConfigSchema, []byte(`"required":["mode","length"]`)) {
			t.Fatalf("unexpected rule definitions: %s", res.Body)
		}
		if canonical != "" && canonical != res.Body.String() {
			t.Fatalf("GET %s returned a different rule catalog", path)
		}
		canonical = res.Body.String()
	}
}

func TestCORS(t *testing.T) {
	s := newServer(t, io.Discard, false)
	for _, tc := range []struct {
		origin, method, headers string
		want                    int
	}{
		{origin, "PATCH", "content-type", 200},
		{origin, "DELETE", "ACCEPT, content-language", 200},
		{"http://localhost:51730", "GET", "", 400},
		{origin, "HEAD", "", 400},
		{origin, "GET", "Content-Type, Authorization", 400},
	} {
		res := send(s, "OPTIONS", "/api/health", "", map[string]string{
			"Origin": tc.origin, "Access-Control-Request-Method": tc.method, "Access-Control-Request-Headers": tc.headers,
		})
		if res.Code != tc.want || res.Header().Get("Vary") != "Origin" || res.Header().Get("Access-Control-Allow-Credentials") != "" ||
			(res.Header().Get("Access-Control-Allow-Origin") == origin) != (tc.origin == origin) {
			t.Fatalf("preflight %+v: %d %v", tc, res.Code, res.Header())
		}
	}
	for _, source := range []string{origin, "https://untrusted.test"} {
		res := send(s, "GET", "/health", "", map[string]string{"Origin": source})
		if res.Code != 200 || (res.Header().Get("Access-Control-Allow-Origin") == origin) != (source == origin) {
			t.Fatalf("simple request from %s: %v", source, res.Header())
		}
	}
}

func TestRequestValidation(t *testing.T) {
	s := newServer(t, io.Discard, false)
	// Exercise the actual DTO and middleware without publishing a business API.
	s.route("/fixture", methods{"POST": func(r *http.Request) (any, error) {
		return readExecuteRequest(r.Body)
	}})
	for _, tc := range []struct{ body, issue string }{
		{"", "missing"}, {"null", "missing"}, {"[]", "model_attributes_type"},
		{"{", "json_invalid"}, {"{} {}", "json_invalid"},
		{`{"client_secret":"fixture-secret"}`, "missing"}, {`{"preview_id":null}`, "string_type"},
		{`{"preview_id":9007199254740993}`, "string_type"}, {`{"preview_id":""}`, "string_too_short"},
	} {
		res := send(s, "POST", "/api/fixture", tc.body, nil)
		var envelope struct {
			Error struct {
				Code    fault.Code
				Details struct{ Errors []fault.ValidationIssue }
			}
		}
		if res.Code != 422 || json.Unmarshal(res.Body.Bytes(), &envelope) != nil ||
			envelope.Error.Code != fault.RequestValidation || len(envelope.Error.Details.Errors) != 1 {
			t.Fatalf("validation: %d %s", res.Code, res.Body)
		}
		issue := envelope.Error.Details.Errors[0]
		if issue.Type != tc.issue || len(issue.Loc) == 0 || issue.Loc[0] != "body" || issue.Msg == "" ||
			strings.Contains(res.Body.String(), "fixture-secret") {
			t.Fatalf("invalid issue: %s", res.Body)
		}
	}
	res := send(s, "POST", "/fixture", `{"preview_id":"测试","unknown":9007199254740993}`, nil)
	if res.Code != 200 || res.Body.String() != `"测试"` {
		t.Fatalf("valid request: %d %s", res.Code, res.Body)
	}
}

func TestJSONTypeValidationDiagnostics(t *testing.T) {
	s := newServer(t, io.Discard, false)
	const listPath = "/api/storages/default-local/files/list"
	for _, tc := range []struct {
		path string
		body string
		want fault.ValidationIssue
	}{
		{listPath, `[]`, fault.ValidationIssue{Type: "model_attributes_type", Loc: []any{"body"}, Msg: "Input should be a valid JSON object"}},
		{listPath, `{"location":[]}`, fault.ValidationIssue{Type: "model_attributes_type", Loc: []any{"body", "location"}, Msg: "Input should be a valid JSON object"}},
		{listPath, `{"location":{"kind":"unknown"}}`, fault.ValidationIssue{Type: "union_tag_invalid", Loc: []any{"body", "location", "kind"}, Msg: "kind must be one of 'root', 'id', or 'path'"}},
		{"/api/storages", `{"provider_type":"local","name":"Local","config":[]}`,
			fault.ValidationIssue{Type: "dict_type", Loc: []any{"body", "config"}, Msg: "Input should be a valid JSON object"}},
		{"/api/storages/default-local/rename/single/execute", `{"operation_id":42,"revision":1,"file_id":"demo.txt","original_name":"demo.txt","target_name":"new.txt"}`,
			fault.ValidationIssue{Type: "uuid_type", Loc: []any{"body", "operation_id"}, Msg: "UUID input must be a string"}},
	} {
		res := send(s, "POST", tc.path, tc.body, nil)
		var envelope struct {
			Error struct {
				Code    fault.Code
				Details struct{ Errors []fault.ValidationIssue }
			}
		}
		if res.Code != 422 || json.Unmarshal(res.Body.Bytes(), &envelope) != nil ||
			envelope.Error.Code != fault.RequestValidation || !reflect.DeepEqual(envelope.Error.Details.Errors, []fault.ValidationIssue{tc.want}) {
			t.Fatalf("%s %s: expected issue %+v, got %d %s", tc.path, tc.body, tc.want, res.Code, res.Body)
		}
	}
}

func TestErrorMapping(t *testing.T) {
	groups := map[int][]fault.Code{
		400: {fault.Application}, 401: {fault.Authentication}, 403: {fault.PermissionDenied},
		404: {fault.NotFound, fault.PreviewNotFound},
		409: {fault.PreviewExpired, fault.StorageChanged, fault.StorageBusy, fault.AccountAlreadyConnected, fault.RenameConflict},
		422: {fault.RequestValidation, fault.Validation, fault.RuleConfiguration},
		429: {fault.RateLimit}, 502: {fault.Provider, fault.RenameOutcomeUnknown},
	}
	for status, codes := range groups {
		for _, code := range codes {
			cause := errors.New("private cause")
			err := fmt.Errorf("private wrapper: %w", &fault.Error{Code: code, Message: "public", Cause: cause})
			got, body := encodeError(err, testID)
			if !errors.Is(err, cause) || got != status || body.Error.Code != code || body.Error.Message != "public" ||
				!reflect.DeepEqual(body.Error.Details, map[string]any{}) {
				t.Fatalf("code %s: %d %+v", code, got, body)
			}
		}
	}
}

func TestRequestLogsAndUnexpectedErrors(t *testing.T) {
	for _, debug := range []bool{false, true} {
		var log bytes.Buffer
		s := newServer(t, &log, debug)
		log.Reset()
		s.route("/panic", methods{"GET": func(*http.Request) (any, error) { panic("fixture-private") }})
		s.route("/error", methods{"GET": func(*http.Request) (any, error) { return nil, errors.New("fixture-private") }})
		headers := map[string]string{"X-Request-ID": testID, "Authorization": "fixture-private"}
		send(s, "GET", "/api/health", "", headers)
		if log.Len() != 0 {
			t.Fatalf("health generated log %s", &log)
		}
		send(s, "GET", "/storage-providers", "", headers)
		if strings.Contains(log.String(), "DEBUG [API]") != debug {
			t.Fatalf("debug level: %s", &log)
		}
		for _, path := range []string{"/api/panic", "/error"} {
			res := send(s, "GET", path+"?code=fixture-private", "", headers)
			if res.Code != 500 || !strings.Contains(res.Body.String(), string(fault.Internal)) ||
				!strings.Contains(res.Body.String(), testID) || strings.Contains(res.Body.String(), "fixture-private") {
				t.Fatalf("unexpected error response: %d %s", res.Code, res.Body)
			}
		}
		headers["X-Request-ID"] = "fixture-private"
		res := send(s, "GET", "/fixture-private", "", headers)
		if len(res.Header().Get("X-Request-ID")) != 36 || strings.Contains(log.String(), "fixture-private") ||
			strings.Contains(log.String(), "request_id="+testID) != debug || strings.Contains(log.String(), "error_stack=") != debug ||
			!strings.Contains(log.String(), "ERROR [API]") || !strings.Contains(log.String(), "route=unmatched") {
			t.Fatalf("request metadata: %s", &log)
		}
	}
}

func TestNilLoggerAndAbortHandlerPanic(t *testing.T) {
	catalog, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}
	ruleReg, err := rules.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	mgr, err := storage.Bootstrap(catalog, statefile.New(filepath.Join(tmp, "settings.json"), nil), filepath.Join(tmp, "files"), storage.ManagerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close(context.Background()) }()
	s := New(origin, mgr, nil, ruleReg, nil, RenameServices{}, nil)

	if res := send(s, "GET", "/health", "", nil); res.Code != 200 {
		t.Fatalf("nil-logger health: %d %s", res.Code, res.Body)
	}
	if res := send(s, "GET", "/rules", "", nil); res.Code != 200 {
		t.Fatalf("nil-logger rules: %d %s", res.Code, res.Body)
	}
	if res := send(s, "GET", "/storages/default-local/auth/status", "", nil); res.Code != 422 {
		t.Fatalf("nil-logger error route: %d %s", res.Code, res.Body)
	}

	s.route("/abort", methods{"GET": func(*http.Request) (any, error) { panic(http.ErrAbortHandler) }})
	func() {
		defer func() {
			if p := recover(); p != http.ErrAbortHandler {
				t.Fatalf("expected http.ErrAbortHandler passthrough, got %v", p)
			}
		}()
		send(s, "GET", "/abort", "", nil)
	}()
}

func TestRequestIDNormalization(t *testing.T) {
	for _, valid := range []string{
		testID,
		strings.ToUpper(testID),
		"{" + strings.ToUpper(testID) + "}",
		"URN:UUID:" + strings.ToUpper(testID),
	} {
		if got := requestID(valid); got != testID {
			t.Fatalf("requestID(%q) = %q, want %q", valid, got, testID)
		}
	}
	for _, invalid := range []string{
		"",
		"{{" + testID + "}}",
		"{" + testID,
		"e590f704-482c47f4-bd78-6f964159cbcb",
		"not-a-uuid",
	} {
		got := requestID(invalid)
		canonical, ok := parseUUID(got)
		if !ok || got != canonical || got == testID || got[14] != '4' {
			t.Fatalf("requestID(%q) = %q, expected fresh UUIDv4", invalid, got)
		}
	}
}

func TestStaticWebUIAndInstanceMetadata(t *testing.T) {
	catalog, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}
	ruleReg, err := rules.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	mgr, err := storage.Bootstrap(catalog, statefile.New(filepath.Join(tmp, "settings.json"), nil), filepath.Join(tmp, "files"), storage.ManagerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close(context.Background()) }()

	var log bytes.Buffer
	static := fstest.MapFS{
		"index.html":       {Data: []byte("<!doctype html><html><script src=\"/assets/app.js\"></script></html>")},
		"assets/app.js":    {Data: []byte("console.log('ok');")},
		"assets/style.css": {Data: []byte("body{color:#000}")},
	}
	s := New(
		"http://localhost:8000",
		mgr,
		nil,
		ruleReg,
		nil,
		RenameServices{},
		logging.New(&log, true),
		WithStaticFS(static),
		WithInstanceMetadata("inst-123", "1.0.0-alpha4"),
	)

	for _, p := range []string{"/", "/index.html"} {
		res := send(s, "GET", p, "", nil)
		if res.Code != 200 || res.Body.String() != string(static["index.html"].Data) ||
			res.Header().Get("Cache-Control") != "no-cache" ||
			res.Header().Get("X-Rename-Studio-Instance") != "inst-123" ||
			!strings.HasPrefix(res.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("GET %s: code=%d headers=%v body=%q", p, res.Code, res.Header(), res.Body.String())
		}
	}

	headRoot := send(s, "HEAD", "/", "", nil)
	if headRoot.Code != 200 || headRoot.Body.Len() != 0 || headRoot.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("HEAD /: code=%d len=%d", headRoot.Code, headRoot.Body.Len())
	}

	jsRes := send(s, "GET", "/assets/app.js", "", nil)
	if jsRes.Code != 200 || jsRes.Body.String() != "console.log('ok');" ||
		!strings.HasPrefix(jsRes.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("GET /assets/app.js: code=%d headers=%v", jsRes.Code, jsRes.Header())
	}

	cssRes := send(s, "GET", "/assets/style.css", "", nil)
	if cssRes.Code != 200 || !strings.HasPrefix(cssRes.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("GET /assets/style.css: code=%d headers=%v", cssRes.Code, cssRes.Header())
	}

	postRoot := send(s, "POST", "/", "", nil)
	if postRoot.Code != 405 || postRoot.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST /: code=%d allow=%q", postRoot.Code, postRoot.Header().Get("Allow"))
	}

	for _, missing := range []string{"/assets", "/assets/missing.js", "/api/not-a-real-route", "/api"} {
		res := send(s, "GET", missing, "", nil)
		if res.Code != 404 || res.Body.String() != `{"detail":"Not Found"}` {
			t.Fatalf("GET %s: code=%d body=%q", missing, res.Code, res.Body.String())
		}
	}

	health := send(s, "GET", "/api/health", "", nil)
	if health.Code != 200 || health.Header().Get("X-Rename-Studio-Instance") != "inst-123" ||
		health.Header().Get("X-Rename-Studio-Version") != "1.0.0-alpha4" {
		t.Fatalf("GET /api/health: code=%d headers=%v", health.Code, health.Header())
	}
	if strings.Contains(log.String(), "/api/not-a-real-route") || strings.Contains(log.String(), "route=/health status=200") {
		t.Fatalf("quiet or unmatched route leaked into log: %s", log.String())
	}
}
