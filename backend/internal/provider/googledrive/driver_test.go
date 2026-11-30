package googledrive_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/config"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/googledrive"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/local"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rules"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type fakeDriveAuth struct {
	refreshes atomic.Int32
}

func (a *fakeDriveAuth) Status() storage.AuthorizationStatus {
	return storage.AuthorizationStatus{Configured: true, Connected: true}
}

func (a *fakeDriveAuth) Disconnect() error {
	return errors.New("unexpected disconnect during driver operation")
}

func (a *fakeDriveAuth) StartAuthorization(string) (storage.AuthorizationStart, error) {
	return storage.AuthorizationStart{}, errors.New("unexpected start authorization")
}

func (a *fakeDriveAuth) FinishAuthorization(context.Context, string, string) error {
	return errors.New("unexpected finish authorization")
}

func (a *fakeDriveAuth) AccessToken(_ context.Context, forceRefresh bool) (string, error) {
	if forceRefresh {
		a.refreshes.Add(1)
	}
	return fmt.Sprintf("fixture-access-%d", a.refreshes.Load()), nil
}

func makeDriveFile(id, name string, parent *string, mimeType string, overrides map[string]any) map[string]any {
	parents := []string{}
	if parent != nil {
		parents = []string{*parent}
	}
	item := map[string]any{
		"id":       id,
		"name":     name,
		"mimeType": mimeType,
		"parents":  parents,
		"trashed":  false,
		"capabilities": map[string]any{
			"canRename":       true,
			"canListChildren": mimeType == googledrive.FolderMIME,
		},
	}
	for k, v := range overrides {
		if v == deleteKey {
			delete(item, k)
		} else {
			item[k] = v
		}
	}
	return item
}

var deleteKey = &struct{}{}

func rootFileObj() map[string]any {
	return makeDriveFile("root-id", "My Drive", nil, googledrive.FolderMIME, nil)
}

func makeFilePage(files []map[string]any, overrides map[string]any) *http.Response {
	if files == nil {
		files = []map[string]any{}
	}
	body := map[string]any{
		"kind":  "drive#fileList",
		"files": files,
	}
	for k, v := range overrides {
		body[k] = v
	}
	return jsonResp(http.StatusOK, body)
}

type batchOutcomeSpec struct {
	index  int
	status int
	body   any
}

func makeBatchHTTPResponse(outcomes []batchOutcomeSpec, reverse bool) *http.Response {
	ordered := slices.Clone(outcomes)
	if reverse {
		slices.Reverse(ordered)
	}
	var buf bytes.Buffer
	for _, out := range ordered {
		rawBody, _ := json.Marshal(out.body)
		fmt.Fprintf(&buf,
			"--test-boundary\r\nContent-Type: application/http\r\nContent-ID: <response-%d>\r\n\r\nHTTP/1.1 %d Result\r\nContent-Type: application/json\r\nRetry-After: 0\r\n\r\n%s\r\n",
			out.index, out.status, rawBody,
		)
	}
	buf.WriteString("--test-boundary--\r\n")
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"multipart/mixed; boundary=test-boundary"}},
		Body:       io.NopCloser(bytes.NewReader(buf.Bytes())),
	}
}

type recordedRequest struct {
	Method string
	Path   string
	Query  url.Values
	Body   []byte
	Header http.Header
}

type parsedBatchReq struct {
	Method string
	URL    *url.URL
	Body   []byte
}

func parseIncomingBatch(t *testing.T, contentType string, body []byte) []parsedBatchReq {
	t.Helper()
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil || mt != "multipart/mixed" {
		t.Fatalf("expected multipart/mixed request, got %q (%v)", contentType, err)
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var out []parsedBatchReq
	for idx := 0; ; idx++ {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read incoming batch part: %v", err)
		}
		if gotID := part.Header.Get("Content-ID"); gotID != strconv.Itoa(idx) {
			t.Fatalf("part %d Content-ID=%q, want %d", idx, gotID, idx)
		}
		raw, err := io.ReadAll(part)
		_ = part.Close()
		if err != nil {
			t.Fatalf("read part body: %v", err)
		}
		req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(raw)))
		if err != nil {
			t.Fatalf("parse embedded HTTP request: %v", err)
		}
		reqBody, _ := io.ReadAll(req.Body)
		_ = req.Body.Close()
		out = append(out, parsedBatchReq{
			Method: req.Method,
			URL:    req.URL,
			Body:   bytes.TrimSpace(reqBody),
		})
	}
	return out
}

func cloneFileMap(src map[string]any) map[string]any {
	raw, _ := json.Marshal(src)
	var dst map[string]any
	_ = json.Unmarshal(raw, &dst)
	return dst
}

func hasSingleParent(item map[string]any, parentID string) bool {
	switch parents := item["parents"].(type) {
	case []any:
		return len(parents) == 1 && parents[0] == parentID
	case []string:
		return len(parents) == 1 && parents[0] == parentID
	default:
		return false
	}
}

type writePair struct {
	fileID string
	name   string
}

var parentQueryPattern = regexp.MustCompile(`'([^']+)' in parents`)

type mockDriveServer struct {
	t           *testing.T
	mu          sync.Mutex
	files       map[string]map[string]any
	pages       map[string]*http.Response
	requests    []recordedRequest
	writes      [][]writePair
	rejectOnce  map[string]int
	failTargets map[string]bool
	dynamicList bool
}

func newMockDriveServer(t *testing.T, files []map[string]any, dynamicList bool) *mockDriveServer {
	t.Helper()
	fileMap := map[string]map[string]any{"root-id": rootFileObj()}
	for _, f := range files {
		id, _ := f["id"].(string)
		fileMap[id] = cloneFileMap(f)
	}
	return &mockDriveServer{
		t:           t,
		files:       fileMap,
		pages:       make(map[string]*http.Response),
		rejectOnce:  make(map[string]int),
		failTargets: make(map[string]bool),
		dynamicList: dynamicList,
	}
}

func (s *mockDriveServer) record(r *http.Request, body []byte) {
	s.requests = append(s.requests, recordedRequest{
		Method: r.Method,
		Path:   r.URL.Path,
		Query:  r.URL.Query(),
		Body:   slices.Clone(body),
		Header: r.Header.Clone(),
	})
}

func (s *mockDriveServer) handle(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handleLocked(r, body)
}

func (s *mockDriveServer) handleLocked(r *http.Request, body []byte) (*http.Response, error) {
	s.record(r, body)
	if r.URL.Host != "www.googleapis.com" {
		s.t.Errorf("unexpected host %q", r.URL.Host)
	}

	switch r.Method {
	case http.MethodPatch:
		if r.URL.Query().Get("supportsAllDrives") != "false" {
			s.t.Errorf("PATCH missing supportsAllDrives=false")
		}
		fileID, _ := url.PathUnescape(strings.TrimPrefix(r.URL.EscapedPath(), "/drive/v3/files/"))
		var payload map[string]string
		if err := json.Unmarshal(body, &payload); err != nil || len(payload) != 1 || payload["name"] == "" {
			s.t.Errorf("invalid PATCH body: %s", body)
		}
		newName := payload["name"]
		s.writes = append(s.writes, []writePair{{fileID: fileID, name: newName}})
		status := http.StatusOK
		if rej, ok := s.rejectOnce[fileID]; ok {
			delete(s.rejectOnce, fileID)
			status = rej
		}
		if s.failTargets[newName] {
			status = http.StatusForbidden
		}
		if status != http.StatusOK {
			reason := "rateLimitExceeded"
			if s.failTargets[newName] {
				reason = "insufficientFilePermissions"
			}
			return jsonResp(status, map[string]any{"error": map[string]any{"errors": []map[string]any{{"reason": reason}}}}), nil
		}
		f := cloneFileMap(s.files[fileID])
		f["name"] = newName
		f["modifiedTime"] = "2026-10-18T02:00:00Z"
		s.files[fileID] = f
		return jsonResp(http.StatusOK, f), nil

	case http.MethodPost:
		if r.URL.String() != googledrive.BatchURL {
			s.t.Errorf("unexpected POST URL %s", r.URL)
		}
		parts := parseIncomingBatch(s.t, r.Header.Get("Content-Type"), body)
		if len(parts) > 0 && parts[0].Method == http.MethodPatch {
			if len(parts) > googledrive.WriteBatchSize {
				s.t.Errorf("write batch size %d exceeded %d", len(parts), googledrive.WriteBatchSize)
			}
			var writes []writePair
			outcomes := make([]batchOutcomeSpec, 0, len(parts))
			for idx, part := range parts {
				if part.Method != http.MethodPatch || !strings.HasPrefix(part.URL.Path, "/drive/v3/files/") {
					s.t.Errorf("invalid write batch part: %s %s", part.Method, part.URL)
				}
				q := part.URL.Query()
				if q.Get("supportsAllDrives") != "false" || q.Get("fields") == "" {
					s.t.Errorf("invalid write part query: %v", q)
				}
				fileID, _ := url.PathUnescape(strings.TrimPrefix(part.URL.EscapedPath(), "/drive/v3/files/"))
				var payload map[string]string
				_ = json.Unmarshal(part.Body, &payload)
				newName := payload["name"]
				writes = append(writes, writePair{fileID: fileID, name: newName})
				status := http.StatusOK
				if rej, ok := s.rejectOnce[fileID]; ok {
					delete(s.rejectOnce, fileID)
					status = rej
				}
				if s.failTargets[newName] {
					status = http.StatusForbidden
				}
				var resBody any
				if status == http.StatusOK {
					f := cloneFileMap(s.files[fileID])
					f["name"] = newName
					f["modifiedTime"] = "2026-10-18T02:00:00Z"
					s.files[fileID] = f
					resBody = f
				} else {
					reason := "rateLimitExceeded"
					if s.failTargets[newName] {
						reason = "insufficientFilePermissions"
					}
					resBody = map[string]any{"error": map[string]any{"errors": []map[string]any{{"reason": reason}}}}
				}
				outcomes = append(outcomes, batchOutcomeSpec{index: idx, status: status, body: resBody})
			}
			s.writes = append(s.writes, writes)
			return makeBatchHTTPResponse(outcomes, true), nil
		}

		// Metadata GET batch.
		if len(parts) > googledrive.ReadBatchSize {
			s.t.Errorf("read batch size %d exceeded %d", len(parts), googledrive.ReadBatchSize)
		}
		outcomes := make([]batchOutcomeSpec, 0, len(parts))
		for idx, part := range parts {
			if part.Method != http.MethodGet || !strings.HasPrefix(part.URL.Path, "/drive/v3/files/") {
				s.t.Errorf("invalid metadata batch part: %s %s", part.Method, part.URL)
			}
			q := part.URL.Query()
			if q.Get("supportsAllDrives") != "false" || !strings.Contains(q.Get("fields"), "canRename") {
				s.t.Errorf("invalid metadata part query: %v", q)
			}
			fileID, _ := url.PathUnescape(strings.TrimPrefix(part.URL.EscapedPath(), "/drive/v3/files/"))
			f, ok := s.files[fileID]
			if !ok {
				outcomes = append(outcomes, batchOutcomeSpec{index: idx, status: http.StatusNotFound, body: map[string]any{"error": map[string]any{"message": "not found"}}})
			} else {
				outcomes = append(outcomes, batchOutcomeSpec{index: idx, status: http.StatusOK, body: f})
			}
		}
		return makeBatchHTTPResponse(outcomes, true), nil

	case http.MethodGet:
		if r.URL.Path == "/drive/v3/files" {
			q := r.URL.Query()
			if q.Get("corpora") != "user" || q.Get("spaces") != "drive" ||
				q.Get("includeItemsFromAllDrives") != "false" || q.Get("supportsAllDrives") != "false" ||
				!strings.Contains(q.Get("q"), "trashed = false") {
				s.t.Errorf("invalid files.list params: %v", q)
			}
			if s.dynamicList {
				m := parentQueryPattern.FindStringSubmatch(q.Get("q"))
				if len(m) != 2 {
					s.t.Fatalf("missing parent query in %q", q.Get("q"))
				}
				parentID := m[1]
				if parentID == "root" {
					parentID = "root-id"
				}
				var children []map[string]any
				for _, item := range s.files {
					if hasSingleParent(item, parentID) {
						children = append(children, item)
					}
				}
				return makeFilePage(children, nil), nil
			}
			token := q.Get("pageToken")
			pageResp, ok := s.pages[token]
			if !ok {
				s.t.Fatalf("unexpected pageToken %q", token)
			}
			raw, _ := io.ReadAll(pageResp.Body)
			pageResp.Body = io.NopCloser(bytes.NewReader(raw))
			return &http.Response{
				StatusCode: pageResp.StatusCode,
				Header:     pageResp.Header.Clone(),
				Body:       io.NopCloser(bytes.NewReader(raw)),
			}, nil
		}
		fileID, _ := url.PathUnescape(strings.TrimPrefix(r.URL.EscapedPath(), "/drive/v3/files/"))
		if fileID == "root" {
			return jsonResp(http.StatusOK, s.files["root-id"]), nil
		}
		f, ok := s.files[fileID]
		if !ok {
			return jsonResp(http.StatusNotFound, map[string]any{"error": map[string]any{"message": "not found"}}), nil
		}
		return jsonResp(http.StatusOK, f), nil
	}
	return textResp(http.StatusMethodNotAllowed, "unsupported"), nil
}

func newTestDriver(handler func(*http.Request) (*http.Response, error), auth storage.AuthService, clk cloud.Clock) *googledrive.Driver {
	if auth == nil {
		auth = &fakeDriveAuth{}
	}
	if clk == nil {
		clk = newInstantClock(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC))
	}
	return googledrive.NewDriver(auth, googledrive.DriverOptions{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(handler),
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		Clock: clk,
	})
}

type mapEngine struct {
	names map[string]string
}

func (e mapEngine) Apply(_ []rules.Spec, items []rules.Item) ([]string, error) {
	out := make([]string, len(items))
	for i, item := range items {
		if renamed, ok := e.names[item.Name]; ok {
			out[i] = renamed
		} else {
			out[i] = item.Name
		}
	}
	return out, nil
}

func setupDriveServices(
	t *testing.T,
	drv *googledrive.Driver,
	cacheDirectories bool,
) (string, *storage.Manager, *directory.Service) {
	t.Helper()
	defs := []storage.ProviderDefinition{
		local.Definition(storage.ProviderInfo{
			ProviderType: "local",
			Locations:    []string{"root", "path", "id"},
			CanRename:    true,
			LocalPicker:  true,
		}),
		{
			Info: storage.ProviderInfo{
				ProviderType: "google_drive",
				Locations:    []string{"root", "id"},
				CanRename:    true,
				BrowserAuth:  true,
			},
			CacheDirectories:    cacheDirectories,
			AcceptsClientSecret: true,
			ValidateConfig:      googledrive.ValidateConfig,
			AuthFactory: func(storage.Record, storage.AuthPersistFunc, storage.AuthGuardFunc) (storage.AuthService, error) {
				return &fakeDriveAuth{}, nil
			},
			DriverFactory: func(storage.Record, storage.AuthService) (storage.Driver, error) {
				return drv, nil
			},
		},
	}
	reg, err := storage.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	cache := directory.NewCache(config.CacheSettings{}, directory.CacheOptions{})
	mgr, err := storage.Bootstrap(reg, statefile.New(filepath.Join(tmp, "settings.json"), nil), filepath.Join(tmp, "files"), storage.ManagerOptions{
		CacheInvalidator: cache,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	secret := testClientSecret
	info, err := mgr.Create(storage.CreateRequest{
		ProviderType: "google_drive",
		Name:         "Drive",
		Config:       map[string]any{"client_id": "client-1"},
		ClientSecret: &secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	dirs := directory.NewService(mgr, cache, directory.ServiceOptions{})
	return info.StorageID, mgr, dirs
}

func TestGoogleHTTPClassificationAndReasonDiagnostics(t *testing.T) {
	cases := []struct {
		status   int
		reason   string
		wantCode fault.Code
	}{
		{401, "authError", fault.Authentication},
		{403, "rateLimitExceeded", fault.RateLimit},
		{403, "userRateLimitExceeded", fault.RateLimit},
		{403, "insufficientFilePermissions", fault.PermissionDenied},
		{403, "dailyLimitExceeded", fault.PermissionDenied},
		{404, "notFound", fault.NotFound},
		{400, "badRequest", fault.Validation},
		{503, "backendError", fault.Provider},
	}
	for _, tc := range cases {
		body, _ := json.Marshal(map[string]any{
			"error": map[string]any{
				"errors":  []any{map[string]any{"reason": 123}, nil, map[string]any{"reason": tc.reason}},
				"message": "must-not-escape",
			},
		})
		reasons := googledrive.ExtractGoogleReasons(body)
		fe := googledrive.MapGoogleError(tc.status, reasons)
		if fe.Code != tc.wantCode {
			t.Errorf("status=%d reason=%s: got %s want %s", tc.status, tc.reason, fe.Code, tc.wantCode)
		}
		if strings.Contains(fe.Message, "must-not-escape") {
			t.Errorf("upstream message leaked: %q", fe.Message)
		}
		wantDetails := map[string]any{
			"provider_type":   "google_drive",
			"provider_status": tc.status,
			"provider_codes":  []string{tc.reason},
			"google_status":   tc.status,
		}
		if !reflect.DeepEqual(fe.Details, wantDetails) {
			t.Errorf("status=%d reason=%s: details=%#v want=%#v", tc.status, tc.reason, fe.Details, wantDetails)
		}
	}

	// Unreadable error reasons fall back cleanly to HTTP status.
	for _, body := range [][]byte{
		[]byte("Forbidden"),
		[]byte(`{"error":{"errors":{"reason":"rateLimitExceeded"}}}`),
	} {
		fe := googledrive.MapGoogleError(http.StatusForbidden, googledrive.ExtractGoogleReasons(body))
		if fe.Code != fault.PermissionDenied {
			t.Fatalf("expected PERMISSION_DENIED, got %s", fe.Code)
		}
		want := map[string]any{
			"provider_type":   "google_drive",
			"provider_status": 403,
			"google_status":   403,
		}
		if !reflect.DeepEqual(fe.Details, want) {
			t.Fatalf("details=%#v want=%#v", fe.Details, want)
		}
	}
}

func TestGoogleRootPaginationEmptyPageTypesPermissionsAndVerify(t *testing.T) {
	rootID := "root-id"
	folder := makeDriveFile("folder", "same", &rootID, googledrive.FolderMIME, map[string]any{"size": "123"})
	doc := makeDriveFile("doc", "Budget.2026", &rootID, "application/vnd.google-apps.spreadsheet", nil)
	shortcut := makeDriveFile("shortcut", "Folder link", &rootID, googledrive.ShortcutMIME, map[string]any{
		"shortcutDetails": map[string]any{"targetId": "outside", "targetMimeType": googledrive.FolderMIME},
	})
	unknown := makeDriveFile("unknown", "unknown.txt", &rootID, "text/plain", map[string]any{"capabilities": map[string]any{}})
	readonly := makeDriveFile("readonly", "readonly.txt", &rootID, "text/plain", map[string]any{
		"size":         "42",
		"modifiedTime": "2026-10-18T01:02:03Z",
		"capabilities": map[string]any{"canRename": false},
	})

	srv := newMockDriveServer(t, nil, false)
	srv.pages[""] = makeFilePage([]map[string]any{folder}, map[string]any{"nextPageToken": "opaque/token?value=1"})
	srv.pages["opaque/token?value=1"] = makeFilePage([]map[string]any{}, map[string]any{"nextPageToken": "last"})
	srv.pages["last"] = makeFilePage([]map[string]any{doc, shortcut, readonly, unknown}, nil)

	drv := newTestDriver(srv.handle, nil, nil)
	listing, err := drv.ReadDirectory(context.Background(), storage.RootLocation(), storage.DirectoryReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if listing.Location == nil || *listing.Location != storage.RootLocation() ||
		listing.ParentLocation != nil || listing.Path != "" ||
		listing.DirectoryID == nil || *listing.DirectoryID != "root-id" {
		t.Fatalf("unexpected root listing header: %+v", listing)
	}
	if len(listing.Breadcrumbs) != 1 || listing.Breadcrumbs[0].Name != "My Drive" || listing.Breadcrumbs[0].Location != storage.RootLocation() {
		t.Fatalf("unexpected breadcrumbs: %+v", listing.Breadcrumbs)
	}
	byID := make(map[string]storage.FileItem, len(listing.Items))
	for _, item := range listing.Items {
		byID[item.ID] = item
		if item.ParentLocation == nil || *item.ParentLocation != storage.RootLocation() {
			t.Fatalf("expected root parent location for %s, got %+v", item.ID, item.ParentLocation)
		}
	}
	if len(byID) != 5 {
		t.Fatalf("expected 5 items, got %d", len(byID))
	}
	if !byID["folder"].IsDirectory || byID["folder"].Size != nil {
		t.Fatalf("folder size should be nil: %+v", byID["folder"])
	}
	if byID["doc"].Size != nil || byID["doc"].MimeType == nil || *byID["doc"].MimeType != "application/vnd.google-apps.spreadsheet" {
		t.Fatalf("unexpected native doc item: %+v", byID["doc"])
	}
	if byID["shortcut"].IsDirectory || byID["shortcut"].CanRename == nil || *byID["shortcut"].CanRename {
		t.Fatalf("shortcut should be non-directory with can_rename=false: %+v", byID["shortcut"])
	}
	if byID["unknown"].CanRename != nil {
		t.Fatalf("unknown capability should keep nil can_rename: %+v", byID["unknown"])
	}
	if byID["readonly"].CanRename == nil || *byID["readonly"].CanRename || byID["readonly"].Size == nil || *byID["readonly"].Size != 42 {
		t.Fatalf("unexpected readonly item: %+v", byID["readonly"])
	}
	if byID["readonly"].ModifiedAt == nil || byID["readonly"].ModifiedAt.Format(time.RFC3339) != "2026-10-18T01:02:03Z" {
		t.Fatalf("unexpected modified_at: %+v", byID["readonly"].ModifiedAt)
	}
	for _, req := range srv.requests {
		if strings.Contains(req.Path, "outside") {
			t.Fatalf("shortcut target must never be contacted: %s", req.Path)
		}
	}

	// Verify mode lists children directly without root metadata or fabricated paths.
	srv.requests = nil
	verified, err := drv.ReadDirectory(context.Background(), storage.RootLocation(), storage.DirectoryReadOptions{Verify: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(srv.requests) != 3 {
		t.Fatalf("expected 3 paginated files.list calls, got %d", len(srv.requests))
	}
	for _, req := range srv.requests {
		if req.Path != "/drive/v3/files" {
			t.Fatalf("verify should only call /drive/v3/files, got %s", req.Path)
		}
	}
	if verified.DirectoryID == nil || *verified.DirectoryID != "root-id" || len(verified.Items) != 5 {
		t.Fatalf("unexpected verified listing: %+v", verified)
	}
	for _, item := range verified.Items {
		if item.ParentLocation == nil || *item.ParentLocation != storage.IDLocation("root-id") || item.Path != "" {
			t.Fatalf("unexpected verified item: %+v", item)
		}
	}
}

func TestGoogleSameNameFoldersSlashNamesAncestryAndListingPermission(t *testing.T) {
	rootID := "root-id"
	bID := "b"
	childID := "child"
	first := makeDriveFile("a", "same", &rootID, googledrive.FolderMIME, nil)
	second := makeDriveFile("b", "same", &rootID, googledrive.FolderMIME, nil)
	child := makeDriveFile("child", "with/slash", &bID, googledrive.FolderMIME, nil)

	srv := newMockDriveServer(t, []map[string]any{first, second, child}, false)
	srv.pages[""] = makeFilePage([]map[string]any{makeDriveFile("file", "sample.txt", &childID, "text/plain", nil)}, nil)

	drv := newTestDriver(srv.handle, nil, nil)
	storageID, _, dirs := setupDriveServices(t, drv, true)
	loc := storage.IDLocation("child")

	listing, err := dirs.ListDirectory(context.Background(), storageID, loc, directory.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if listing.Path != "same/with/slash" ||
		listing.DirectoryID == nil || *listing.DirectoryID != "child" ||
		listing.ParentLocation == nil || *listing.ParentLocation != storage.IDLocation("b") {
		t.Fatalf("unexpected listing: %+v", listing)
	}
	wantCrumbs := []storage.DirectoryBreadcrumb{
		{Name: "My Drive", Location: storage.RootLocation()},
		{Name: "same", Location: storage.IDLocation("b")},
		{Name: "with/slash", Location: storage.IDLocation("child")},
	}
	if !reflect.DeepEqual(listing.Breadcrumbs, wantCrumbs) {
		t.Fatalf("breadcrumbs=%+v want=%+v", listing.Breadcrumbs, wantCrumbs)
	}

	// Second call hits directory cache with no extra network requests.
	cached, err := dirs.ListDirectory(context.Background(), storageID, loc, directory.ListOptions{})
	if err != nil || !reflect.DeepEqual(cached, listing) {
		t.Fatalf("cached listing mismatch: %+v %v", cached, err)
	}
	gotPaths := make([]string, len(srv.requests))
	for i, req := range srv.requests {
		gotPaths[i] = req.Path
	}
	wantPaths := []string{"/drive/v3/files/root", "/drive/v3/files/child", "/drive/v3/files/b", "/drive/v3/files"}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Fatalf("request paths=%v want=%v", gotPaths, wantPaths)
	}

	item, err := drv.GetMetadata(context.Background(), "child")
	if err != nil || *item.Location != *listing.Location || *item.ParentLocation != *listing.ParentLocation {
		t.Fatalf("get metadata child mismatch: %+v %v", item, err)
	}
	rootItem, err := drv.GetMetadata(context.Background(), "root")
	if err != nil || *rootItem.Location != storage.RootLocation() || rootItem.ParentLocation != nil || rootItem.CanRename == nil || *rootItem.CanRename {
		t.Fatalf("get metadata root mismatch: %+v %v", rootItem, err)
	}

	srv.mu.Lock()
	srv.files["child"]["capabilities"] = map[string]any{"canRename": true, "canListChildren": false}
	srv.mu.Unlock()
	_, err = drv.ReadDirectory(context.Background(), loc, storage.DirectoryReadOptions{})
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.PermissionDenied {
		t.Fatalf("expected PERMISSION_DENIED when canListChildren=false, got %v", err)
	}
}

func TestGoogleDirectoryBoundaryRejectsUnsupportedLocationsAndPaths(t *testing.T) {
	// PathLocation must be rejected without touching the network.
	noNet := newTestDriver(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("PathLocation must not contact network: %s", r.URL)
		return nil, nil
	}, nil, nil)
	for _, loc := range []storage.Location{storage.PathLocation(""), storage.PathLocation("same/child")} {
		_, err := noNet.ReadDirectory(context.Background(), loc, storage.DirectoryReadOptions{})
		var fe *fault.Error
		if !errors.As(err, &fe) || fe.Code != fault.Validation {
			t.Fatalf("expected VALIDATION_ERROR for %+v, got %v", loc, err)
		}
	}

	rootID := "root-id"
	for _, failure := range []string{"shared_drive", "outside_root", "trashed_item", "trashed_ancestor", "shortcut", "cycle"} {
		t.Run(failure, func(t *testing.T) {
			folder := makeDriveFile("folder", "Folder", &rootID, googledrive.FolderMIME, nil)
			parent := makeDriveFile("parent", "Parent", &rootID, googledrive.FolderMIME, nil)
			switch failure {
			case "shared_drive":
				folder["driveId"] = "shared-drive-id"
			case "outside_root":
				folder["parents"] = []string{}
			case "trashed_item":
				folder["trashed"] = true
			case "trashed_ancestor":
				folder["parents"] = []string{"parent"}
				parent["trashed"] = true
			case "shortcut":
				folder["mimeType"] = googledrive.ShortcutMIME
			case "cycle":
				folder["parents"] = []string{"parent"}
				parent["parents"] = []string{"folder"}
			}
			srv := newMockDriveServer(t, []map[string]any{folder, parent}, false)
			drv := newTestDriver(srv.handle, nil, nil)
			_, err := drv.ReadDirectory(context.Background(), storage.IDLocation("folder"), storage.DirectoryReadOptions{})
			if err == nil {
				t.Fatalf("expected boundary rejection for %s", failure)
			}
			for _, req := range srv.requests {
				if req.Path == "/drive/v3/files" {
					t.Fatalf("boundary failure %s must not call files.list", failure)
				}
			}
		})
	}
}

func TestGoogleListingFailureNeverReturnsPartialDirectory(t *testing.T) {
	rootID := "root-id"
	otherParent := "elsewhere"
	cases := []string{"incomplete", "repeated_token", "duplicate_item", "wrong_parent", "malformed_item", "malformed_page", "page_failed"}
	for _, failure := range cases {
		t.Run(failure, func(t *testing.T) {
			file := makeDriveFile("file", "file.txt", &rootID, "text/plain", nil)
			srv := newMockDriveServer(t, nil, false)
			srv.pages[""] = makeFilePage([]map[string]any{file}, map[string]any{"nextPageToken": "next"})
			switch failure {
			case "incomplete":
				srv.pages["next"] = makeFilePage(nil, map[string]any{"incompleteSearch": true})
			case "repeated_token":
				srv.pages["next"] = makeFilePage(nil, map[string]any{"nextPageToken": "next"})
			case "duplicate_item":
				srv.pages["next"] = makeFilePage([]map[string]any{file}, nil)
			case "wrong_parent":
				srv.pages["next"] = makeFilePage([]map[string]any{makeDriveFile("other", "other.txt", &otherParent, "text/plain", nil)}, nil)
			case "malformed_item":
				srv.pages["next"] = makeFilePage([]map[string]any{{"id": "other", "name": "broken"}}, nil)
			case "malformed_page":
				srv.pages["next"] = jsonResp(http.StatusOK, map[string]any{"unexpected": []any{}})
			case "page_failed":
				srv.pages["next"] = jsonResp(http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "invalid page token"}})
			}
			drv := newTestDriver(srv.handle, nil, nil)
			_, err := drv.ReadDirectory(context.Background(), storage.RootLocation(), storage.DirectoryReadOptions{})
			var fe *fault.Error
			if !errors.As(err, &fe) || (fe.Code != fault.Provider && fe.Code != fault.Validation) {
				t.Fatalf("expected PROVIDER/VALIDATION error for %s, got %v", failure, err)
			}
		})
	}
}

func TestGoogleMetadataBatchesKeepOrderReuseAncestorsAndEnforceBoundaries(t *testing.T) {
	rootID := "root-id"
	leftID := "left"
	rightID := "right"
	left := makeDriveFile(leftID, "same", &rootID, googledrive.FolderMIME, nil)
	right := makeDriveFile(rightID, "same", &rootID, googledrive.FolderMIME, nil)

	count := googledrive.ReadBatchSize + 1
	files := []map[string]any{left, right}
	for i := range count {
		p := &rightID
		if i%2 == 1 {
			p = &leftID
		}
		files = append(files, makeDriveFile(strconv.Itoa(i), fmt.Sprintf("file-%d", i), p, "text/plain", nil))
	}
	srv := newMockDriveServer(t, files, false)
	drv := newTestDriver(srv.handle, nil, nil)

	requested := make([]string, count)
	for i := range count {
		requested[i] = strconv.Itoa(count - 1 - i)
	}
	items, err := drv.GetMetadataMany(context.Background(), requested)
	if err != nil {
		t.Fatal(err)
	}
	gotIDs := make([]string, len(items))
	for i, item := range items {
		gotIDs[i] = item.ID
	}
	if !reflect.DeepEqual(gotIDs, requested) {
		t.Fatalf("order mismatch: got first 5 %v want %v", gotIDs[:5], requested[:5])
	}

	var batchSizes []int
	for _, req := range srv.requests {
		if req.Method == http.MethodPost {
			parts := parseIncomingBatch(t, req.Header.Get("Content-Type"), req.Body)
			batchSizes = append(batchSizes, len(parts))
		}
	}
	wantSizes := []int{googledrive.ReadBatchSize, 1, 2}
	if !reflect.DeepEqual(batchSizes, wantSizes) {
		t.Fatalf("batch sizes=%v want=%v", batchSizes, wantSizes)
	}

	// Boundary checks inside metadata batch.
	for _, failure := range []string{"outside_root", "shared_drive", "trashed", "wrong_id", "nonfolder_parent"} {
		t.Run(failure, func(t *testing.T) {
			first := makeDriveFile("first", "first", &rootID, "text/plain", nil)
			second := makeDriveFile("second", "second", &rootID, "text/plain", nil)
			switch failure {
			case "outside_root":
				second["parents"] = []string{}
			case "shared_drive":
				second["driveId"] = "shared-drive"
			case "trashed":
				second["trashed"] = true
			case "wrong_id":
				second["id"] = "unexpected"
			case "nonfolder_parent":
				second["parents"] = []string{"first"}
			}
			subSrv := newMockDriveServer(t, []map[string]any{first, second}, false)
			subDrv := newTestDriver(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodPost {
					return makeBatchHTTPResponse([]batchOutcomeSpec{
						{index: 0, status: http.StatusOK, body: first},
						{index: 1, status: http.StatusOK, body: second},
					}, false), nil
				}
				return subSrv.handle(r)
			}, nil, nil)
			if _, err := subDrv.GetMetadataMany(context.Background(), []string{"first", "second"}); err == nil {
				t.Fatalf("expected boundary failure for %s", failure)
			}
		})
	}
}

func TestGoogleMalformedBatchRejectsPartialAndRecordsLaterCooldown(t *testing.T) {
	rootID := "root-id"
	failures := []string{"not_multipart", "missing", "duplicate", "unexpected", "bad_http", "bad_json", "truncated"}

	for _, failure := range failures {
		t.Run(failure, func(t *testing.T) {
			clk := newStepClock(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC))
			first := makeDriveFile("first", "first", &rootID, "text/plain", nil)
			second := makeDriveFile("second", "second", &rootID, "text/plain", nil)
			srv := newMockDriveServer(t, []map[string]any{first, second}, false)

			drv := newTestDriver(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodPost {
					return srv.handle(r)
				}
				if failure == "not_multipart" {
					return jsonResp(http.StatusOK, map[string]any{"files": []any{first, second}}), nil
				}
				outcomes := []batchOutcomeSpec{
					{index: 0, status: http.StatusOK, body: first},
					{index: 1, status: http.StatusOK, body: second},
				}
				switch failure {
				case "missing":
					outcomes = outcomes[:1]
				case "duplicate":
					outcomes[1] = batchOutcomeSpec{index: 0, status: http.StatusOK, body: second}
				case "unexpected":
					outcomes[1] = batchOutcomeSpec{index: 2, status: http.StatusOK, body: second}
				case "bad_json":
					outcomes[1] = batchOutcomeSpec{index: 1, status: http.StatusTooManyRequests, body: map[string]any{"error": map[string]any{"errors": []map[string]any{{"reason": "rateLimitExceeded"}}}}}
				}
				resp := makeBatchHTTPResponse(outcomes, false)
				raw, _ := io.ReadAll(resp.Body)
				switch failure {
				case "bad_http":
					raw = bytes.Replace(raw, []byte("HTTP/1.1 200"), []byte("INVALID 200"), 1)
				case "bad_json":
					firstBytes, _ := json.Marshal(first)
					raw = bytes.Replace(raw, firstBytes, []byte("not-json"), 1)
					raw = bytes.ReplaceAll(raw, []byte("Retry-After: 0"), []byte("Retry-After: 60"))
				case "truncated":
					raw = bytes.TrimSuffix(raw, []byte("--test-boundary--\r\n"))
				}
				resp.Body = io.NopCloser(bytes.NewReader(raw))
				return resp, nil
			}, nil, clk)

			_, err := drv.GetMetadataMany(context.Background(), []string{"first", "second"})
			var fe *fault.Error
			if !errors.As(err, &fe) || fe.Code != fault.Provider {
				t.Fatalf("expected PROVIDER_ERROR for %s, got %v", failure, err)
			}

			if failure == "bad_json" {
				// Earlier malformed 200 part must not prevent later 429 part from extending cooldown.
				done := make(chan error, 1)
				go func() {
					_, callErr := drv.GetSingleMetadata(context.Background(), "root-id")
					done <- callErr
				}()
				if wait := clk.NextWait(t); wait != 60*time.Second {
					t.Fatalf("expected 60s cooldown wait, got %v", wait)
				}
				clk.Advance(60 * time.Second)
				if err := <-done; err != nil {
					t.Fatalf("post-cooldown call failed: %v", err)
				}
			}
		})
	}
}

func TestGoogleMetadataBatchRetriesOnlyFailedPartsAndAppliesConnectionCooldown(t *testing.T) {
	rootID := "root-id"
	for _, status := range []int{401, 403, 429, 503} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			clk := newStepClock(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC))
			first := makeDriveFile("first", "first", &rootID, "text/plain", nil)
			second := makeDriveFile("second", "second", &rootID, "text/plain", nil)
			peerFile := makeDriveFile("peer", "peer", &rootID, "text/plain", nil)
			srv := newMockDriveServer(t, []map[string]any{first, second, peerFile}, false)
			auth := &fakeDriveAuth{}

			var mu sync.Mutex
			var batches [][]string
			drv := newTestDriver(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodPost {
					return srv.handle(r)
				}
				body, _ := io.ReadAll(r.Body)
				parts := parseIncomingBatch(t, r.Header.Get("Content-Type"), body)
				ids := make([]string, len(parts))
				for i, p := range parts {
					ids[i], _ = url.PathUnescape(strings.TrimPrefix(p.URL.EscapedPath(), "/drive/v3/files/"))
				}
				mu.Lock()
				batches = append(batches, ids)
				callNum := len(batches)
				mu.Unlock()
				if callNum == 1 {
					resp := makeBatchHTTPResponse([]batchOutcomeSpec{
						{index: 0, status: http.StatusOK, body: first},
						{index: 1, status: status, body: map[string]any{"error": map[string]any{"errors": []map[string]any{{"reason": "userRateLimitExceeded"}}}}},
					}, false)
					if status == 403 || status == 429 {
						raw, _ := io.ReadAll(resp.Body)
						raw = bytes.ReplaceAll(raw, []byte("Retry-After: 0"), []byte("Retry-After: 60"))
						resp.Body = io.NopCloser(bytes.NewReader(raw))
					}
					return resp, nil
				}
				return makeBatchHTTPResponse([]batchOutcomeSpec{{index: 0, status: http.StatusOK, body: second}}, false), nil
			}, auth, clk)

			var items []storage.FileItem
			var err error
			if status == 403 || status == 429 {
				doneMain := make(chan struct{})
				go func() {
					items, err = drv.GetMetadataMany(context.Background(), []string{"first", "second"})
					close(doneMain)
				}()
				if wait := clk.NextWait(t); wait != 60*time.Second {
					t.Fatalf("expected 60s wait, got %v", wait)
				}
				donePeer := make(chan error, 1)
				go func() {
					_, pErr := drv.GetSingleMetadata(context.Background(), "peer")
					donePeer <- pErr
				}()
				if wait := clk.NextWait(t); wait != 60*time.Second {
					t.Fatalf("peer should also wait 60s on shared cooldown, got %v", wait)
				}
				// Separate driver instance must not be blocked by this connection's cooldown.
				otherDrv := newTestDriver(srv.handle, nil, nil)
				if otherItem, oErr := otherDrv.GetSingleMetadata(context.Background(), "peer"); oErr != nil || otherItem.ID != "peer" {
					t.Fatalf("separate driver should succeed immediately: %+v %v", otherItem, oErr)
				}
				clk.Advance(60 * time.Second)
				<-doneMain
				if pErr := <-donePeer; pErr != nil {
					t.Fatalf("peer failed after cooldown: %v", pErr)
				}
			} else {
				items, err = drv.GetMetadataMany(context.Background(), []string{"first", "second"})
			}
			if err != nil {
				t.Fatalf("GetMetadataMany failed: %v", err)
			}
			if len(items) != 2 || items[0].ID != "first" || items[1].ID != "second" {
				t.Fatalf("unexpected items: %+v", items)
			}
			wantBatches := [][]string{{"first", "second"}, {"second"}}
			if !reflect.DeepEqual(batches, wantBatches) {
				t.Fatalf("batches=%v want=%v", batches, wantBatches)
			}
			wantRefreshes := int32(0)
			if status == 401 {
				wantRefreshes = 1
			}
			if auth.refreshes.Load() != wantRefreshes {
				t.Fatalf("refreshes=%d want=%d", auth.refreshes.Load(), wantRefreshes)
			}
		})
	}
}

func TestGoogleReadErrorsBoundedAndCooldownApplied(t *testing.T) {
	rootID := "root-id"
	cases := []struct {
		status    int
		reason    string
		wantCode  fault.Code
		wantCalls int32
	}{
		{401, "authError", fault.Authentication, 2},
		{403, "insufficientFilePermissions", fault.PermissionDenied, 1},
		{403, "rateLimitExceeded", fault.RateLimit, 4},
		{404, "notFound", fault.NotFound, 1},
		{429, "rateLimitExceeded", fault.RateLimit, 4},
		{503, "backendError", fault.Provider, 4},
	}

	for _, tc := range cases {
		t.Run(fmt.Sprintf("%d_%s", tc.status, tc.reason), func(t *testing.T) {
			clk := newStepClock(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC))
			var calls atomic.Int32
			auth := &fakeDriveAuth{}
			drv := newTestDriver(func(r *http.Request) (*http.Response, error) {
				n := calls.Add(1)
				if n > 4 {
					return jsonResp(http.StatusOK, makeDriveFile("after", "after", &rootID, "text/plain", nil)), nil
				}
				delay := "0"
				if tc.wantCode == fault.RateLimit && n == 4 {
					delay = "60"
				}
				resp := jsonResp(tc.status, map[string]any{
					"error": map[string]any{
						"message": "fixture-secret-must-not-echo",
						"errors":  []map[string]any{{"reason": tc.reason}},
					},
				})
				resp.Header.Set("Retry-After", delay)
				return resp, nil
			}, auth, clk)

			_, err := drv.ReadDirectory(context.Background(), storage.RootLocation(), storage.DirectoryReadOptions{})
			var fe *fault.Error
			if !errors.As(err, &fe) || fe.Code != tc.wantCode {
				t.Fatalf("expected %s, got %v", tc.wantCode, err)
			}
			if strings.Contains(fe.Message, "fixture-secret-must-not-echo") {
				t.Fatalf("upstream message leaked: %q", fe.Message)
			}
			if calls.Load() != tc.wantCalls {
				t.Fatalf("calls=%d want=%d", calls.Load(), tc.wantCalls)
			}
			wantRefreshes := int32(0)
			if tc.status == 401 {
				wantRefreshes = 1
			}
			if auth.refreshes.Load() != wantRefreshes {
				t.Fatalf("refreshes=%d want=%d", auth.refreshes.Load(), wantRefreshes)
			}
			if tc.wantCode == fault.RateLimit {
				done := make(chan error, 1)
				go func() {
					_, e := drv.GetSingleMetadata(context.Background(), "after")
					done <- e
				}()
				if wait := clk.NextWait(t); wait != 60*time.Second {
					t.Fatalf("expected 60s wait after exhausted rate limit, got %v", wait)
				}
				clk.Advance(60 * time.Second)
				if e := <-done; e != nil {
					t.Fatalf("after-cooldown read failed: %v", e)
				}
				if calls.Load() != 5 {
					t.Fatalf("expected 5th call after cooldown, got %d", calls.Load())
				}
			}
		})
	}
}

func TestGoogleDirectoryBrowsingCacheHintsNavigateRefreshAndConflictRetry(t *testing.T) {
	rootID := "root-id"
	aID, bID, cID, dID := "a", "b", "c", "d"
	srv := newMockDriveServer(t, []map[string]any{
		makeDriveFile("other", "Same", &rootID, googledrive.FolderMIME, nil),
		makeDriveFile("a", "Same", &rootID, googledrive.FolderMIME, nil),
		makeDriveFile("b", "with/slash", &aID, googledrive.FolderMIME, nil),
		makeDriveFile("c", "C", &bID, googledrive.FolderMIME, nil),
		makeDriveFile("d", "D", &cID, googledrive.FolderMIME, nil),
		makeDriveFile("file", "File", &dID, "text/plain", nil),
	}, true)
	drv := newTestDriver(srv.handle, nil, nil)
	storageID, _, dirs := setupDriveServices(t, drv, true)

	chain := []storage.Location{
		storage.RootLocation(),
		storage.IDLocation("a"),
		storage.IDLocation("b"),
		storage.IDLocation("c"),
		storage.IDLocation("d"),
	}
	var listing storage.DirectoryListing
	var err error
	for i, loc := range chain {
		var pLoc *storage.Location
		if i > 0 {
			p := chain[i-1]
			pLoc = &p
		}
		listing, err = dirs.ListDirectory(context.Background(), storageID, loc, directory.ListOptions{ParentLocation: pLoc})
		if err != nil {
			t.Fatal(err)
		}
	}
	if listing.Items[0].Path != "Same/with/slash/C/D/File" {
		t.Fatalf("unexpected nested path: %q", listing.Items[0].Path)
	}
	// Root alias by real root-id hits cached root.
	rootAlias, err := dirs.ListDirectory(context.Background(), storageID, storage.IDLocation("root-id"), directory.ListOptions{})
	if err != nil || *rootAlias.Location != storage.RootLocation() {
		t.Fatalf("root alias mismatch: %+v %v", rootAlias, err)
	}
	gotShortPaths := make([]string, len(srv.requests))
	for i, r := range srv.requests {
		gotShortPaths[i] = strings.TrimPrefix(r.Path, "/drive/v3/")
	}
	wantShortPaths := []string{"files/root", "files", "files", "files", "files", "files"}
	if !reflect.DeepEqual(gotShortPaths, wantShortPaths) {
		t.Fatalf("browsing request paths=%v want=%v", gotShortPaths, wantShortPaths)
	}

	// Missing target does not evict cached root.
	srv.requests = nil
	_, err = dirs.ListDirectory(context.Background(), storageID, storage.IDLocation("missing"), directory.ListOptions{})
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.NotFound {
		t.Fatalf("expected NOT_FOUND for missing folder, got %v", err)
	}
	if len(srv.requests) != 1 || srv.requests[0].Path != "/drive/v3/files/missing" {
		t.Fatalf("missing target requests=%+v", srv.requests)
	}

	// Empty folder hint verifies live permission via GET /files/{id}.
	emptySrv := newMockDriveServer(t, []map[string]any{
		makeDriveFile("folder", "Folder", &rootID, googledrive.FolderMIME, map[string]any{
			"capabilities": map[string]any{"canListChildren": nil},
		}),
	}, true)
	emptyDrv := newTestDriver(emptySrv.handle, nil, nil)
	emptySID, _, emptyDirs := setupDriveServices(t, emptyDrv, true)
	rootListing, err := emptyDirs.ListDirectory(context.Background(), emptySID, storage.RootLocation(), directory.ListOptions{})
	if err != nil || rootListing.Items[0].CanListChildren != nil {
		t.Fatalf("unexpected root listing: %+v %v", rootListing, err)
	}
	emptySrv.mu.Lock()
	emptySrv.files["folder"]["capabilities"] = map[string]any{"canListChildren": true}
	emptySrv.requests = nil
	emptySrv.mu.Unlock()
	pRoot := storage.RootLocation()
	openedEmpty, err := emptyDirs.ListDirectory(context.Background(), emptySID, storage.IDLocation("folder"), directory.ListOptions{ParentLocation: &pRoot})
	if err != nil || len(openedEmpty.Items) != 0 || *openedEmpty.ParentLocation != storage.RootLocation() {
		t.Fatalf("unexpected empty folder listing: %+v %v", openedEmpty, err)
	}
	if len(emptySrv.requests) != 2 ||
		emptySrv.requests[0].Path != "/drive/v3/files" ||
		emptySrv.requests[1].Path != "/drive/v3/files/folder" {
		t.Fatalf("expected empty folder live verification [files, files/folder], got %+v", emptySrv.requests)
	}

	// Structural conflict invalidates hint and retries live cleanly.
	folderID := "folder"
	conflictSrv := newMockDriveServer(t, []map[string]any{
		makeDriveFile(folderID, "Folder", &rootID, googledrive.FolderMIME, nil),
		makeDriveFile("child", "Child", &folderID, "text/plain", nil),
	}, true)
	rejectOnce := true
	wrongParent := "wrong-folder"
	conflictDrv := newTestDriver(func(r *http.Request) (*http.Response, error) {
		resp, hErr := conflictSrv.handle(r)
		if hErr == nil && rejectOnce && strings.Contains(r.URL.Query().Get("q"), "'folder' in parents") {
			rejectOnce = false
			return makeFilePage([]map[string]any{makeDriveFile("child", "Child", &wrongParent, "text/plain", nil)}, nil), nil
		}
		return resp, hErr
	}, nil, nil)
	cSID, _, cDirs := setupDriveServices(t, conflictDrv, true)
	if _, err := cDirs.ListDirectory(context.Background(), cSID, storage.RootLocation(), directory.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	conflictSrv.requests = nil
	opened, err := cDirs.ListDirectory(context.Background(), cSID, storage.IDLocation("folder"), directory.ListOptions{ParentLocation: &pRoot})
	if err != nil || len(opened.Items) != 1 || opened.Items[0].ID != "child" {
		t.Fatalf("structural conflict retry failed: %+v %v", opened, err)
	}
	gotConflictPaths := make([]string, len(conflictSrv.requests))
	for i, r := range conflictSrv.requests {
		gotConflictPaths[i] = strings.TrimPrefix(r.Path, "/drive/v3/")
	}
	wantConflictPaths := []string{"files", "files/root", "files/folder", "files"}
	if !reflect.DeepEqual(gotConflictPaths, wantConflictPaths) {
		t.Fatalf("conflict retry paths=%v want=%v", gotConflictPaths, wantConflictPaths)
	}
}

func TestGoogleNamePolicyAndSingleRenameContract(t *testing.T) {
	extParent := "external-parent"
	mimeType := "application/vnd.google-apps.spreadsheet"
	srv := newMockDriveServer(t, []map[string]any{
		makeDriveFile("doc/?", "Budget", &extParent, mimeType, map[string]any{"driveId": "shared-drive"}),
	}, true)
	drv := newTestDriver(srv.handle, nil, nil)

	for _, bad := range []string{"", " \t", "bad\x00name"} {
		if googledrive.ValidateName(bad) == nil {
			t.Fatalf("expected %q to fail validation", bad)
		}
	}
	for _, okName := range []string{"CON", `a/b\c:*?`, "trailing. ", strings.Repeat("文", 300)} {
		if googledrive.ValidateName(okName) != nil {
			t.Fatalf("expected %q to pass validation", okName)
		}
		if drv.NormalizeName(okName) != okName {
			t.Fatalf("NormalizeName changed %q", okName)
		}
	}
	if drv.NormalizeName("A") == drv.NormalizeName("a") {
		t.Fatal("Google Drive NormalizeName must remain case-sensitive")
	}

	item, err := drv.RenameSingle(context.Background(), "doc/?", "预算/2026")
	if err != nil {
		t.Fatal(err)
	}
	if item.ID != "doc/?" || item.Name != "预算/2026" ||
		item.Location == nil || *item.Location != storage.IDLocation("doc/?") ||
		item.ParentLocation == nil || *item.ParentLocation != storage.IDLocation("external-parent") ||
		item.MimeType == nil || *item.MimeType != mimeType ||
		item.ModifiedAt == nil || item.Path != nil || item.ParentPath != nil {
		t.Fatalf("unexpected single rename result: %+v", item)
	}
	if len(srv.requests) != 1 || srv.requests[0].Method != http.MethodPatch {
		t.Fatalf("expected single PATCH request, got %+v", srv.requests)
	}
	meta, err := drv.GetSingleMetadata(context.Background(), item.ID)
	if err != nil || !reflect.DeepEqual(meta, item) {
		t.Fatalf("GetSingleMetadata mismatch: %+v vs %+v (%v)", meta, item, err)
	}

	// Single PATCH faults never replay writes; moved parent succeeds with updated parent_location.
	rootID := "root-id"
	for _, faultKind := range []string{"transport", "503", "malformed", "wrong_id", "moved"} {
		t.Run("fault_"+faultKind, func(t *testing.T) {
			fSrv := newMockDriveServer(t, []map[string]any{makeDriveFile("a", "A", &rootID, "text/plain", nil)}, true)
			fDrv := newTestDriver(func(r *http.Request) (*http.Response, error) {
				resp, hErr := fSrv.handle(r)
				if r.Method != http.MethodPatch {
					return resp, hErr
				}
				switch faultKind {
				case "transport":
					return nil, errors.New("Response lost")
				case "503":
					return textResp(http.StatusServiceUnavailable, ""), nil
				case "malformed":
					return textResp(http.StatusOK, "Response lost"), nil
				case "wrong_id":
					d := cloneFileMap(fSrv.files["a"])
					d["id"] = "other"
					return jsonResp(http.StatusOK, d), nil
				case "moved":
					d := cloneFileMap(fSrv.files["a"])
					d["parents"] = []string{"elsewhere"}
					return jsonResp(http.StatusOK, d), nil
				}
				return resp, hErr
			}, nil, nil)

			res, err := fDrv.RenameSingle(context.Background(), "a", "AA")
			if faultKind == "moved" {
				if err != nil || res.Name != "AA" || res.ParentLocation == nil || *res.ParentLocation != storage.IDLocation("elsewhere") || res.Path != nil {
					t.Fatalf("moved single rename unexpected: %+v %v", res, err)
				}
			} else {
				var fe *fault.Error
				if !errors.As(err, &fe) || fe.Code != fault.RenameOutcomeUnknown {
					t.Fatalf("expected RENAME_OUTCOME_UNKNOWN for %s, got %v", faultKind, err)
				}
			}
			if len(fSrv.writes) != 1 || len(fSrv.requests) != 1 {
				t.Fatalf("write must not replay: writes=%d requests=%d", len(fSrv.writes), len(fSrv.requests))
			}
		})
	}

	// Single PATCH retries explicit 401 and 429 refusals.
	for _, status := range []int{401, 429} {
		t.Run(fmt.Sprintf("retry_%d", status), func(t *testing.T) {
			clk := newStepClock(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC))
			rSrv := newMockDriveServer(t, []map[string]any{makeDriveFile("a", "A", &rootID, "text/plain", nil)}, true)
			rSrv.rejectOnce["a"] = status
			auth := &fakeDriveAuth{}
			rDrv := newTestDriver(func(r *http.Request) (*http.Response, error) {
				resp, hErr := rSrv.handle(r)
				if hErr == nil && resp.StatusCode == http.StatusTooManyRequests {
					resp.Header.Set("Retry-After", "60")
				}
				return resp, hErr
			}, auth, clk)

			var res storage.RenameFile
			var err error
			if status == 429 {
				done := make(chan struct{})
				go func() {
					res, err = rDrv.RenameSingle(context.Background(), "a", "AA")
					close(done)
				}()
				if wait := clk.NextWait(t); wait != 60*time.Second {
					t.Fatalf("expected 60s cooldown wait, got %v", wait)
				}
				clk.Advance(60 * time.Second)
				<-done
			} else {
				res, err = rDrv.RenameSingle(context.Background(), "a", "AA")
			}
			if err != nil || res.Name != "AA" || len(rSrv.writes) != 2 {
				t.Fatalf("single retry failed: res=%+v err=%v writes=%d", res, err, len(rSrv.writes))
			}
			wantRefreshes := int32(0)
			if status == 401 {
				wantRefreshes = 1
			}
			if auth.refreshes.Load() != wantRefreshes {
				t.Fatalf("refreshes=%d want=%d", auth.refreshes.Load(), wantRefreshes)
			}
		})
	}
}

func TestGoogleWriteBatchRetriesUnknownStopBoundsPreflightAndAmbiguity(t *testing.T) {
	rootID := "root-id"

	// 1. Write batch retries only explicitly refused parts (401/403 rateLimit/429).
	for _, status := range []int{401, 403, 429} {
		t.Run(fmt.Sprintf("retry_part_%d", status), func(t *testing.T) {
			clk := newStepClock(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC))
			srv := newMockDriveServer(t, []map[string]any{
				makeDriveFile("a", "A", &rootID, "text/plain", nil),
				makeDriveFile("b", "B", &rootID, "text/plain", nil),
			}, true)
			srv.rejectOnce["b"] = status
			auth := &fakeDriveAuth{}
			drv := newTestDriver(func(r *http.Request) (*http.Response, error) {
				resp, hErr := srv.handle(r)
				if hErr == nil && (status == 403 || status == 429) && r.Method == http.MethodPost {
					raw, _ := io.ReadAll(resp.Body)
					srv.mu.Lock()
					firstWrite := len(srv.writes) == 1
					srv.mu.Unlock()
					if bytes.Contains(raw, []byte("Retry-After: 0")) && firstWrite {
						raw = bytes.ReplaceAll(raw, []byte("Retry-After: 0"), []byte("Retry-After: 60"))
					}
					resp.Body = io.NopCloser(bytes.NewReader(raw))
				}
				return resp, hErr
			}, auth, clk)

			var out map[string]storage.RenameOutcome
			if status == 403 || status == 429 {
				done := make(chan struct{})
				go func() {
					out = drv.RenameMany(context.Background(), []storage.RenameRequest{
						{FileID: "a", NewName: "AA"},
						{FileID: "b", NewName: "BB"},
					})
					close(done)
				}()
				if wait := clk.NextWait(t); wait != 60*time.Second {
					t.Fatalf("expected 60s wait, got %v", wait)
				}
				clk.Advance(60 * time.Second)
				<-done
			} else {
				out = drv.RenameMany(context.Background(), []storage.RenameRequest{
					{FileID: "a", NewName: "AA"},
					{FileID: "b", NewName: "BB"},
				})
			}
			if out["a"].Err != nil || out["a"].File.Name != "AA" || out["b"].Err != nil || out["b"].File.Name != "BB" {
				t.Fatalf("unexpected outcomes: %+v", out)
			}
			wantWrites := [][]writePair{
				{{fileID: "a", name: "AA"}, {fileID: "b", name: "BB"}},
				{{fileID: "b", name: "BB"}},
			}
			if !reflect.DeepEqual(srv.writes, wantWrites) {
				t.Fatalf("writes=%+v want=%+v", srv.writes, wantWrites)
			}
		})
	}

	// 2. Write part retry is bounded (401 -> 2 attempts, 429 -> 4 attempts).
	for _, tc := range []struct {
		status   int
		wantCode fault.Code
		attempts int
	}{
		{401, fault.Authentication, 2},
		{429, fault.RateLimit, 4},
	} {
		t.Run(fmt.Sprintf("bounded_%d", tc.status), func(t *testing.T) {
			srv := newMockDriveServer(t, []map[string]any{makeDriveFile("a", "A", &rootID, "text/plain", nil)}, true)
			drv := newTestDriver(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodPost {
					srv.mu.Lock()
					srv.rejectOnce["a"] = tc.status
					srv.mu.Unlock()
				}
				return srv.handle(r)
			}, nil, nil)
			out := drv.RenameMany(context.Background(), []storage.RenameRequest{{FileID: "a", NewName: "AA"}})
			var fe *fault.Error
			if !errors.As(out["a"].Err, &fe) || fe.Code != tc.wantCode {
				t.Fatalf("expected %s, got %v", tc.wantCode, out["a"].Err)
			}
			if len(srv.writes) != tc.attempts {
				t.Fatalf("attempts=%d want=%d", len(srv.writes), tc.attempts)
			}
		})
	}

	// 3. Unknown part prevents retrying other refused parts and preserves their real error.
	t.Run("unknown_prevents_retry", func(t *testing.T) {
		srv := newMockDriveServer(t, []map[string]any{
			makeDriveFile("a", "A", &rootID, "text/plain", nil),
			makeDriveFile("b", "B", &rootID, "text/plain", nil),
		}, true)
		srv.rejectOnce = map[string]int{"a": 503, "b": 429}
		out := newTestDriver(srv.handle, nil, nil).RenameMany(context.Background(), []storage.RenameRequest{
			{FileID: "a", NewName: "AA"},
			{FileID: "b", NewName: "BB"},
		})
		var feA, feB *fault.Error
		if !errors.As(out["a"].Err, &feA) || feA.Code != fault.RenameOutcomeUnknown {
			t.Fatalf("expected RENAME_OUTCOME_UNKNOWN for a, got %v", out["a"].Err)
		}
		if !errors.As(out["b"].Err, &feB) || feB.Code != fault.RateLimit {
			t.Fatalf("expected RATE_LIMIT_ERROR for b, got %v", out["b"].Err)
		}
		if len(srv.writes) != 1 {
			t.Fatalf("expected 1 write batch, got %d", len(srv.writes))
		}
	})

	// 4. 41-item split into [40, 1] keeping successes and permanent failures.
	t.Run("split_41_items", func(t *testing.T) {
		mimes := []string{"text/plain", googledrive.FolderMIME, "application/vnd.google-apps.document"}
		files := make([]map[string]any, 41)
		reqs := make([]storage.RenameRequest, 41)
		for i := range 41 {
			id := strconv.Itoa(i)
			files[i] = makeDriveFile(id, fmt.Sprintf("old-%d", i), &rootID, mimes[i%len(mimes)], nil)
			reqs[i] = storage.RenameRequest{FileID: id, NewName: fmt.Sprintf("new-%d", i)}
		}
		srv := newMockDriveServer(t, files, true)
		srv.failTargets["new-1"] = true
		out := newTestDriver(srv.handle, nil, nil).RenameMany(context.Background(), reqs)
		if len(srv.writes) != 2 || len(srv.writes[0]) != 40 || len(srv.writes[1]) != 1 {
			t.Fatalf("expected [40, 1] write batches, got %d batches", len(srv.writes))
		}
		var fe *fault.Error
		if !errors.As(out["1"].Err, &fe) || fe.Code != fault.PermissionDenied {
			t.Fatalf("expected PERMISSION_DENIED for item 1, got %v", out["1"].Err)
		}
		for i := range 41 {
			if i == 1 {
				continue
			}
			id := strconv.Itoa(i)
			if out[id].Err != nil || out[id].File.Name != fmt.Sprintf("new-%d", i) {
				t.Fatalf("item %s failed unexpectedly: %+v", id, out[id])
			}
		}
	})

	// 5. Preflight enforces scope and permissions without writing.
	for _, kind := range []string{"root", "shortcut", "readonly", "outside", "shared", "trashed"} {
		t.Run("preflight_"+kind, func(t *testing.T) {
			item := makeDriveFile("item", "Old", &rootID, "text/plain", nil)
			switch kind {
			case "shortcut":
				item["mimeType"] = googledrive.ShortcutMIME
			case "readonly":
				item["capabilities"] = map[string]any{"canRename": false}
			case "outside":
				item["parents"] = []string{}
			case "shared":
				item["driveId"] = "shared-drive"
			case "trashed":
				item["trashed"] = true
			}
			srv := newMockDriveServer(t, []map[string]any{item}, true)
			targetID := "item"
			if kind == "root" {
				targetID = "root-id"
			}
			out := newTestDriver(srv.handle, nil, nil).RenameMany(context.Background(), []storage.RenameRequest{{FileID: targetID, NewName: "New"}})
			if out[targetID].Err == nil || len(srv.writes) != 0 {
				t.Fatalf("preflight %s should fail without writes: out=%+v writes=%d", kind, out[targetID], len(srv.writes))
			}
		})
	}

	// 6. Ambiguous write responses never replay.
	for _, faultKind := range []string{"outer_503", "part_503", "malformed", "missing_part", "wrong_id", "moved"} {
		t.Run("ambiguous_"+faultKind, func(t *testing.T) {
			srv := newMockDriveServer(t, []map[string]any{
				makeDriveFile("a", "A", &rootID, "text/plain", nil),
				makeDriveFile("b", "B", &rootID, "text/plain", nil),
			}, true)
			drv := newTestDriver(func(r *http.Request) (*http.Response, error) {
				var body []byte
				if r.Body != nil {
					body, _ = io.ReadAll(r.Body)
					r.Body = io.NopCloser(bytes.NewReader(body))
				}
				resp, hErr := srv.handle(r)
				if r.Method != http.MethodPost || !bytes.Contains(body, []byte("\r\nPATCH ")) {
					return resp, hErr
				}
				switch faultKind {
				case "outer_503":
					return textResp(http.StatusServiceUnavailable, ""), nil
				case "malformed":
					return textResp(http.StatusOK, "Response lost"), nil
				case "part_503":
					return makeBatchHTTPResponse([]batchOutcomeSpec{
						{index: 0, status: http.StatusServiceUnavailable, body: map[string]any{}},
						{index: 1, status: http.StatusOK, body: srv.files["b"]},
					}, false), nil
				case "missing_part":
					return makeBatchHTTPResponse([]batchOutcomeSpec{
						{index: 1, status: http.StatusOK, body: srv.files["b"]},
					}, false), nil
				case "wrong_id":
					d := cloneFileMap(srv.files["a"])
					d["id"] = "other"
					return makeBatchHTTPResponse([]batchOutcomeSpec{
						{index: 0, status: http.StatusOK, body: d},
						{index: 1, status: http.StatusOK, body: srv.files["b"]},
					}, false), nil
				case "moved":
					d := cloneFileMap(srv.files["a"])
					d["parents"] = []string{"elsewhere"}
					return makeBatchHTTPResponse([]batchOutcomeSpec{
						{index: 0, status: http.StatusOK, body: d},
						{index: 1, status: http.StatusOK, body: srv.files["b"]},
					}, false), nil
				}
				return resp, hErr
			}, nil, nil)

			out := drv.RenameMany(context.Background(), []storage.RenameRequest{
				{FileID: "a", NewName: "AA"},
				{FileID: "b", NewName: "BB"},
			})
			var fe *fault.Error
			if !errors.As(out["a"].Err, &fe) || fe.Code != fault.RenameOutcomeUnknown {
				t.Fatalf("expected RENAME_OUTCOME_UNKNOWN for %s, got %v", faultKind, out["a"].Err)
			}
			if len(srv.writes) != 1 {
				t.Fatalf("ambiguous write replayed: writes=%d", len(srv.writes))
			}
		})
	}
}

func TestGoogleRenameServicesIntegrationAndLostWriteReconciliation(t *testing.T) {
	rootID := "root-id"

	// 1. Unexpected returned name in single rename reports actual_name.
	t.Run("unexpected_actual_name", func(t *testing.T) {
		srv := newMockDriveServer(t, []map[string]any{makeDriveFile("a", "A", &rootID, "text/plain", nil)}, true)
		drv := newTestDriver(func(r *http.Request) (*http.Response, error) {
			resp, err := srv.handle(r)
			if r.Method == http.MethodPatch {
				srv.mu.Lock()
				srv.files["a"]["name"] = "External"
				f := cloneFileMap(srv.files["a"])
				srv.mu.Unlock()
				return jsonResp(http.StatusOK, f), nil
			}
			return resp, err
		}, nil, nil)
		sid, mgr, dirs := setupDriveServices(t, drv, false)
		singleSvc := rename.NewSingleRenameService(mgr, dirs, rename.SingleOptions{})
		res, err := singleSvc.Execute(context.Background(), sid, rename.SingleExecuteRequest{
			OperationID:  "op-1",
			Revision:     1,
			FileID:       "a",
			OriginalName: "A",
			TargetName:   "AA",
			Location:     storage.RootLocation(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Items[0].Status != rename.StatusFailed ||
			res.Items[0].ErrorCode == nil || *res.Items[0].ErrorCode != fault.Provider ||
			res.Items[0].ActualName == nil || *res.Items[0].ActualName != "External" {
			t.Fatalf("unexpected single result: %+v", res.Items[0])
		}
	})

	// 2. Preview preserves existing duplicates and case sensitivity, blocks new conflicts.
	t.Run("preview_duplicates_and_case_sensitivity", func(t *testing.T) {
		cases := []struct {
			names map[string]string
			valid bool
		}{
			{map[string]string{}, true},
			{map[string]string{"Old": "New"}, true},
			{map[string]string{"Old": "Same"}, false},
			{map[string]string{"Old": "same"}, true},
			{map[string]string{"Same": "New", "Old": "New"}, false},
		}
		for _, tc := range cases {
			srv := newMockDriveServer(t, []map[string]any{
				makeDriveFile("a", "Same", &rootID, "text/plain", nil),
				makeDriveFile("b", "Same", &rootID, "text/plain", nil),
				makeDriveFile("c", "Old", &rootID, "text/plain", nil),
			}, true)
			drv := newTestDriver(srv.handle, nil, nil)
			sid, mgr, dirs := setupDriveServices(t, drv, false)
			store := rename.NewPreviewStore(rename.StoreOptions{})
			previewSvc := rename.NewPreviewService(mgr, dirs, mapEngine{names: tc.names}, store, rename.ServiceOptions{})
			execSvc := rename.NewExecuteService(mgr, dirs, store, previewSvc, rename.ExecuteOptions{})
			rootLoc := storage.RootLocation()
			prev, err := previewSvc.Preview(context.Background(), rename.PreviewRequest{
				StorageID: sid,
				Location:  &rootLoc,
				FileIDs:   []string{"a", "b", "c"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if prev.Valid != tc.valid || len(srv.writes) != 0 {
				t.Fatalf("names=%v: valid=%v want=%v writes=%d", tc.names, prev.Valid, tc.valid, len(srv.writes))
			}
			if tc.names["Old"] == "New" && len(tc.names) == 1 {
				execResp, err := execSvc.Execute(context.Background(), prev.PreviewID)
				if err != nil || execResp.Status != rename.ExecutionCompleted ||
					execResp.Items[0].Status != rename.StatusSkipped ||
					execResp.Items[1].Status != rename.StatusSkipped ||
					execResp.Items[2].Status != rename.StatusRenamed {
					t.Fatalf("unexpected execute response: %+v %v", execResp, err)
				}
			}
		}
	})

	// 3. Revalidation catches permission and occupancy changes before any write.
	for _, change := range []string{"permission", "occupied"} {
		t.Run("revalidate_"+change, func(t *testing.T) {
			folderID := "folder"
			srv := newMockDriveServer(t, []map[string]any{
				makeDriveFile(folderID, "Folder", &rootID, googledrive.FolderMIME, nil),
				makeDriveFile("other-folder", "Other", &rootID, googledrive.FolderMIME, nil),
				makeDriveFile("a", "A", &folderID, "text/plain", nil),
			}, true)
			drv := newTestDriver(srv.handle, nil, nil)
			sid, mgr, dirs := setupDriveServices(t, drv, true)
			store := rename.NewPreviewStore(rename.StoreOptions{})
			previewSvc := rename.NewPreviewService(mgr, dirs, mapEngine{}, store, rename.ServiceOptions{})
			execSvc := rename.NewExecuteService(mgr, dirs, store, previewSvc, rename.ExecuteOptions{})

			folderLoc := storage.IDLocation(folderID)
			rootLoc := storage.RootLocation()
			if _, err := dirs.ListDirectory(context.Background(), sid, rootLoc, directory.ListOptions{}); err != nil {
				t.Fatal(err)
			}
			if _, err := dirs.ListDirectory(context.Background(), sid, folderLoc, directory.ListOptions{ParentLocation: &rootLoc}); err != nil {
				t.Fatal(err)
			}
			prev, err := previewSvc.Preview(context.Background(), rename.PreviewRequest{
				StorageID:  sid,
				Location:   &folderLoc,
				FileIDs:    []string{"a"},
				TargetName: strPtr("B"),
			})
			if err != nil || !prev.Valid {
				t.Fatalf("preview failed: %+v %v", prev, err)
			}
			srv.mu.Lock()
			if change == "permission" {
				srv.files["a"]["capabilities"] = map[string]any{"canRename": false}
			} else {
				srv.files["other"] = makeDriveFile("other", "B", &folderID, "text/plain", nil)
			}
			srv.requests = nil
			srv.mu.Unlock()

			_, err = execSvc.Execute(context.Background(), prev.PreviewID)
			var fe *fault.Error
			if !errors.As(err, &fe) || fe.Code != fault.PreviewExpired {
				t.Fatalf("expected PREVIEW_EXPIRED, got %v", err)
			}
			if len(srv.writes) != 0 {
				t.Fatalf("revalidation failure must not write: %d", len(srv.writes))
			}
			if len(srv.requests) != 1 || srv.requests[0].Path != "/drive/v3/files" {
				t.Fatalf("revalidation should only call files.list, got %+v", srv.requests)
			}
		})
	}

	// 4. 81-item lost write reconciliation without replay (recoverable vs unreadable).
	for _, unreadable := range []bool{false, true} {
		name := "reconcile_recovered"
		if unreadable {
			name = "reconcile_unreadable"
		}
		t.Run(name, func(t *testing.T) {
			files := make([]map[string]any, 81)
			fileIDs := make([]string, 81)
			nameMap := make(map[string]string, 81)
			for i := range 81 {
				id := strconv.Itoa(i)
				fileIDs[i] = id
				files[i] = makeDriveFile(id, "old-"+id, &rootID, "text/plain", nil)
				nameMap["old-"+id] = "new-" + id
			}
			srv := newMockDriveServer(t, files, true)
			var lostMu sync.Mutex
			lostIDs := make(map[string]bool)

			drv := newTestDriver(func(r *http.Request) (*http.Response, error) {
				if unreadable && r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/drive/v3/files/") {
					id := strings.TrimPrefix(r.URL.Path, "/drive/v3/files/")
					lostMu.Lock()
					isLost := lostIDs[id]
					lostMu.Unlock()
					if isLost {
						return jsonResp(http.StatusNotFound, map[string]any{"error": map[string]any{"message": "not found"}}), nil
					}
				}
				var body []byte
				if r.Body != nil {
					body, _ = io.ReadAll(r.Body)
					r.Body = io.NopCloser(bytes.NewReader(body))
				}
				resp, err := srv.handle(r)
				if r.Method == http.MethodPost && bytes.Contains(body, []byte("\r\nPATCH ")) {
					lostMu.Lock()
					if len(lostIDs) == 0 {
						srv.mu.Lock()
						lastBatch := srv.writes[len(srv.writes)-1]
						srv.mu.Unlock()
						for _, wp := range lastBatch {
							lostIDs[wp.fileID] = true
						}
						lostMu.Unlock()
						return nil, errors.New("Response lost after commit")
					}
					lostMu.Unlock()
				}
				return resp, err
			}, nil, nil)

			sid, mgr, dirs := setupDriveServices(t, drv, false)
			store := rename.NewPreviewStore(rename.StoreOptions{})
			previewSvc := rename.NewPreviewService(mgr, dirs, mapEngine{names: nameMap}, store, rename.ServiceOptions{})
			execSvc := rename.NewExecuteService(mgr, dirs, store, previewSvc, rename.ExecuteOptions{})
			rootLoc := storage.RootLocation()
			prev, err := previewSvc.Preview(context.Background(), rename.PreviewRequest{
				StorageID: sid,
				Location:  &rootLoc,
				FileIDs:   fileIDs,
			})
			if err != nil {
				t.Fatal(err)
			}
			res, err := execSvc.Execute(context.Background(), prev.PreviewID)
			if err != nil {
				t.Fatal(err)
			}

			// Every attempted file must be written at most once (never replayed).
			counts := make(map[string]int)
			for _, batch := range srv.writes {
				for _, wp := range batch {
					counts[wp.fileID]++
				}
			}
			for id, c := range counts {
				if c != 1 {
					t.Fatalf("file %s written %d times (replayed)", id, c)
				}
			}

			var batchLens []int
			for _, batch := range srv.writes {
				batchLens = append(batchLens, len(batch))
			}
			if unreadable {
				if !reflect.DeepEqual(batchLens, []int{40, 40}) {
					t.Fatalf("expected [40, 40] write batches when unreadable, got %v", batchLens)
				}
				if res.Status != rename.ExecutionIncomplete || res.Counts.Renamed != 40 || res.Counts.Unknown != 40 || res.Counts.Skipped != 1 {
					t.Fatalf("unexpected unreadable counts: status=%s counts=%+v", res.Status, res.Counts)
				}
				last := res.Items[len(res.Items)-1]
				if last.Status != rename.StatusSkipped || last.Details["reason"] != "RENAME_NOT_ATTEMPTED" {
					t.Fatalf("last item should be skipped with RENAME_NOT_ATTEMPTED: %+v", last)
				}
			} else {
				if res.Status != rename.ExecutionCompleted || !reflect.DeepEqual(batchLens, []int{40, 40, 1}) {
					t.Fatalf("expected completed [40, 40, 1], got status=%s batches=%v", res.Status, batchLens)
				}
			}
			prog, err := execSvc.Progress(prev.PreviewID)
			if err != nil || prog.Processed != 81 {
				t.Fatalf("unexpected progress: %+v %v", prog, err)
			}
		})
	}
}
