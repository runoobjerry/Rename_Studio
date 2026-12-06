package googledrive_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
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
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename/scheduler"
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

func (a *fakeDriveAuth) BuildAuthorizationURL(string, string, string) (string, error) {
	return "", errors.New("unexpected build authorization url")
}

func (a *fakeDriveAuth) ExchangeAndLoadProfile(context.Context, string, string, string) (storage.TokenSet, storage.AccountProfile, error) {
	return storage.TokenSet{}, storage.AccountProfile{}, errors.New("unexpected exchange")
}

func (a *fakeDriveAuth) RefreshTokens(context.Context, string, string) (storage.TokenSet, error) {
	return storage.TokenSet{}, errors.New("unexpected refresh")
}

func (a *fakeDriveAuth) TokenSnapshot() (storage.TokenSnapshot, error) {
	return storage.TokenSnapshot{
		AccessToken: fmt.Sprintf("fixture-access-%d", a.refreshes.Load()),
		Usable:      true,
	}, nil
}

func (a *fakeDriveAuth) ApplyCredentials(storage.TokenSet, storage.AccountProfile) {}
func (a *fakeDriveAuth) ApplyTokens(storage.TokenSet)                              {}
func (a *fakeDriveAuth) ClearCredentials()                                         {}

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
	maps.Copy(item, overrides)
	return item
}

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
	maps.Copy(body, overrides)
	return jsonResp(http.StatusOK, body)
}

type recordedRequest struct {
	Method string
	Path   string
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
	writes      []writePair
	rejectOnce  map[string]int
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
		dynamicList: dynamicList,
	}
}

func (s *mockDriveServer) record(r *http.Request) {
	s.requests = append(s.requests, recordedRequest{
		Method: r.Method,
		Path:   r.URL.Path,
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
	s.record(r)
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
		s.writes = append(s.writes, writePair{fileID: fileID, name: newName})
		status := http.StatusOK
		if rej, ok := s.rejectOnce[fileID]; ok {
			delete(s.rejectOnce, fileID)
			status = rej
		}
		if status != http.StatusOK {
			reason := "rateLimitExceeded"
			return jsonResp(status, map[string]any{"error": map[string]any{"errors": []map[string]any{{"reason": reason}}}}), nil
		}
		f := cloneFileMap(s.files[fileID])
		f["name"] = newName
		f["modifiedTime"] = "2026-10-18T02:00:00Z"
		s.files[fileID] = f
		return jsonResp(http.StatusOK, f), nil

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

func newTestDriver(handler func(*http.Request) (*http.Response, error), tokens storage.TokenSource, clk cloud.Clock) *googledrive.Driver {
	if tokens == nil {
		tokens = &fakeDriveAuth{}
	}
	if clk == nil {
		clk = newInstantClock(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC))
	}
	return googledrive.NewDriver(tokens, googledrive.DriverOptions{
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
			AuthFactory: func(storage.Record) (storage.AuthService, error) {
				return &fakeDriveAuth{}, nil
			},
			DriverFactory: func(storage.Record, storage.TokenSource) (storage.Driver, error) {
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
	info, err := mgr.Create(storage.CreateRequest{
		ProviderType: "google_drive",
		Name:         "Drive",
		Config:       map[string]any{"client_id": "client-1"},
		ClientSecret: new(testClientSecret),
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
	listing, err := drv.ReadDirectory(t.Context(), storage.RootLocation(), storage.DirectoryReadOptions{})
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
	verified, err := drv.ReadDirectory(t.Context(), storage.RootLocation(), storage.DirectoryReadOptions{Verify: true})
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

	listing, err := dirs.ListDirectory(t.Context(), storageID, loc, directory.ListOptions{})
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
	if !slices.Equal(listing.Breadcrumbs, wantCrumbs) {
		t.Fatalf("breadcrumbs=%+v want=%+v", listing.Breadcrumbs, wantCrumbs)
	}

	// Second call hits directory cache with no extra network requests.
	cached, err := dirs.ListDirectory(t.Context(), storageID, loc, directory.ListOptions{})
	if err != nil || !reflect.DeepEqual(cached, listing) {
		t.Fatalf("cached listing mismatch: %+v %v", cached, err)
	}
	gotPaths := make([]string, len(srv.requests))
	for i, req := range srv.requests {
		gotPaths[i] = req.Path
	}
	wantPaths := []string{"/drive/v3/files/root", "/drive/v3/files/child", "/drive/v3/files/b", "/drive/v3/files"}
	if !slices.Equal(gotPaths, wantPaths) {
		t.Fatalf("request paths=%v want=%v", gotPaths, wantPaths)
	}

	item, err := drv.GetMetadata(t.Context(), "child")
	if err != nil || *item.Location != *listing.Location || *item.ParentLocation != *listing.ParentLocation {
		t.Fatalf("get metadata child mismatch: %+v %v", item, err)
	}
	rootItem, err := drv.GetMetadata(t.Context(), "root")
	if err != nil || *rootItem.Location != storage.RootLocation() || rootItem.ParentLocation != nil || rootItem.CanRename == nil || *rootItem.CanRename {
		t.Fatalf("get metadata root mismatch: %+v %v", rootItem, err)
	}

	srv.mu.Lock()
	srv.files["child"]["capabilities"] = map[string]any{"canRename": true, "canListChildren": false}
	srv.mu.Unlock()
	_, err = drv.ReadDirectory(t.Context(), loc, storage.DirectoryReadOptions{})
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.PermissionDenied {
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
		_, err := noNet.ReadDirectory(t.Context(), loc, storage.DirectoryReadOptions{})
		if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.Validation {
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
			_, err := drv.ReadDirectory(t.Context(), storage.IDLocation("folder"), storage.DirectoryReadOptions{})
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
			_, err := drv.ReadDirectory(t.Context(), storage.RootLocation(), storage.DirectoryReadOptions{})
			if fe, ok := errors.AsType[*fault.Error](err); !ok || (fe.Code != fault.Provider && fe.Code != fault.Validation) {
				t.Fatalf("expected PROVIDER/VALIDATION error for %s, got %v", failure, err)
			}
		})
	}
}

func TestGoogleMetadataReadsKeepOrderReuseAncestorsAndEnforceBoundaries(t *testing.T) {
	rootID := "root-id"
	leftID := "left"
	rightID := "right"
	left := makeDriveFile(leftID, "same", &rootID, googledrive.FolderMIME, nil)
	right := makeDriveFile(rightID, "same", &rootID, googledrive.FolderMIME, nil)

	count := 7
	files := []map[string]any{left, right}
	for i := range count {
		p := &rightID
		if i%2 == 1 {
			p = &leftID
		}
		files = append(files, makeDriveFile(strconv.Itoa(i), fmt.Sprintf("file-%d", i), p, "text/plain", nil))
	}
	srv := newMockDriveServer(t, files, false)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var readMu sync.Mutex
	var active, peak int
	started := make(chan struct{}, count)
	release := make(chan struct{})
	drv := newTestDriver(func(r *http.Request) (*http.Response, error) {
		id := strings.TrimPrefix(r.URL.Path, "/drive/v3/files/")
		if _, err := strconv.Atoi(id); err != nil {
			return srv.handle(r)
		}
		readMu.Lock()
		active++
		peak = max(peak, active)
		readMu.Unlock()
		defer func() {
			readMu.Lock()
			active--
			readMu.Unlock()
		}()
		started <- struct{}{}
		select {
		case <-release:
			return srv.handle(r)
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}, nil, nil)

	requested := make([]string, count)
	for i := range count {
		requested[i] = strconv.Itoa(count - 1 - i)
	}
	requested = append(requested, requested[0])
	released := make(chan error, 1)
	go func() {
		defer close(release)
		for range 3 {
			select {
			case <-started:
			case <-ctx.Done():
				released <- ctx.Err()
				return
			}
		}
		released <- nil
	}()
	items, err := drv.GetMetadataMany(ctx, requested)
	if releaseErr := <-released; releaseErr != nil {
		t.Fatalf("expected three concurrent file reads: %v", releaseErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if peak != 3 {
		t.Fatalf("peak concurrent file reads=%d, want 3", peak)
	}
	gotIDs := make([]string, len(items))
	for i, item := range items {
		gotIDs[i] = item.ID
	}
	if !slices.Equal(gotIDs, requested) {
		t.Fatalf("order mismatch: got %v want %v", gotIDs, requested)
	}

	reads := make(map[string]int)
	for _, req := range srv.requests {
		if req.Method != http.MethodGet {
			t.Fatalf("expected direct GET, got %s %s", req.Method, req.Path)
		}
		reads[strings.TrimPrefix(req.Path, "/drive/v3/files/")]++
	}
	for _, id := range append([]string{"root", leftID, rightID}, requested...) {
		if reads[id] != 1 {
			t.Fatalf("reads for %q = %d, want 1", id, reads[id])
		}
	}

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
				if r.URL.Path == "/drive/v3/files/second" && failure == "wrong_id" {
					return jsonResp(http.StatusOK, second), nil
				}
				return subSrv.handle(r)
			}, nil, nil)
			items, err := subDrv.GetMetadataMany(t.Context(), []string{"first", "second"})
			if err == nil || items != nil {
				t.Fatalf("expected boundary error without partial results, got items=%v err=%v", items, err)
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

			_, err := drv.ReadDirectory(t.Context(), storage.RootLocation(), storage.DirectoryReadOptions{})
			fe, ok := errors.AsType[*fault.Error](err)
			if !ok || fe.Code != tc.wantCode {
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
					_, e := drv.GetSingleMetadata(t.Context(), "after")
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
			pLoc = new(chain[i-1])
		}
		listing, err = dirs.ListDirectory(t.Context(), storageID, loc, directory.ListOptions{ParentLocation: pLoc})
		if err != nil {
			t.Fatal(err)
		}
	}
	if listing.Items[0].Path != "Same/with/slash/C/D/File" {
		t.Fatalf("unexpected nested path: %q", listing.Items[0].Path)
	}
	// Root alias by real root-id hits cached root.
	rootAlias, err := dirs.ListDirectory(t.Context(), storageID, storage.IDLocation("root-id"), directory.ListOptions{})
	if err != nil || *rootAlias.Location != storage.RootLocation() {
		t.Fatalf("root alias mismatch: %+v %v", rootAlias, err)
	}
	gotShortPaths := make([]string, len(srv.requests))
	for i, r := range srv.requests {
		gotShortPaths[i] = strings.TrimPrefix(r.Path, "/drive/v3/")
	}
	wantShortPaths := []string{"files/root", "files", "files", "files", "files", "files"}
	if !slices.Equal(gotShortPaths, wantShortPaths) {
		t.Fatalf("browsing request paths=%v want=%v", gotShortPaths, wantShortPaths)
	}

	// Missing target does not evict cached root.
	srv.requests = nil
	_, err = dirs.ListDirectory(t.Context(), storageID, storage.IDLocation("missing"), directory.ListOptions{})
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.NotFound {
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
	rootListing, err := emptyDirs.ListDirectory(t.Context(), emptySID, storage.RootLocation(), directory.ListOptions{})
	if err != nil || rootListing.Items[0].CanListChildren != nil {
		t.Fatalf("unexpected root listing: %+v %v", rootListing, err)
	}
	emptySrv.mu.Lock()
	emptySrv.files["folder"]["capabilities"] = map[string]any{"canListChildren": true}
	emptySrv.requests = nil
	emptySrv.mu.Unlock()
	pRoot := storage.RootLocation()
	openedEmpty, err := emptyDirs.ListDirectory(t.Context(), emptySID, storage.IDLocation("folder"), directory.ListOptions{ParentLocation: &pRoot})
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
	if _, err := cDirs.ListDirectory(t.Context(), cSID, storage.RootLocation(), directory.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	conflictSrv.requests = nil
	opened, err := cDirs.ListDirectory(t.Context(), cSID, storage.IDLocation("folder"), directory.ListOptions{ParentLocation: &pRoot})
	if err != nil || len(opened.Items) != 1 || opened.Items[0].ID != "child" {
		t.Fatalf("structural conflict retry failed: %+v %v", opened, err)
	}
	gotConflictPaths := make([]string, len(conflictSrv.requests))
	for i, r := range conflictSrv.requests {
		gotConflictPaths[i] = strings.TrimPrefix(r.Path, "/drive/v3/")
	}
	wantConflictPaths := []string{"files", "files/root", "files/folder", "files"}
	if !slices.Equal(gotConflictPaths, wantConflictPaths) {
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

	item, err := drv.RenameSingle(t.Context(), "doc/?", "预算/2026")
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
	meta, err := drv.GetSingleMetadata(t.Context(), item.ID)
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

			res, err := fDrv.RenameSingle(t.Context(), "a", "AA")
			if faultKind == "moved" {
				if err != nil || res.Name != "AA" || res.ParentLocation == nil || *res.ParentLocation != storage.IDLocation("elsewhere") || res.Path != nil {
					t.Fatalf("moved single rename unexpected: %+v %v", res, err)
				}
			} else {
				if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.RenameOutcomeUnknown {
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
					res, err = rDrv.RenameSingle(t.Context(), "a", "AA")
					close(done)
				}()
				if wait := clk.NextWait(t); wait != 60*time.Second {
					t.Fatalf("expected 60s cooldown wait, got %v", wait)
				}
				clk.Advance(60 * time.Second)
				<-done
			} else {
				res, err = rDrv.RenameSingle(t.Context(), "a", "AA")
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
		singleSvc := rename.NewSingleRenameService(mgr, dirs, scheduler.New(nil), rename.SingleOptions{})
		res, err := singleSvc.Execute(t.Context(), sid, rename.SingleExecuteRequest{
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
			execSvc := rename.NewExecuteService(mgr, dirs, store, previewSvc, scheduler.New(nil), rename.ExecuteOptions{})
			rootLoc := storage.RootLocation()
			prev, err := previewSvc.Preview(t.Context(), rename.PreviewRequest{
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
				execResp, err := execSvc.Execute(t.Context(), prev.PreviewID)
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
			execSvc := rename.NewExecuteService(mgr, dirs, store, previewSvc, scheduler.New(nil), rename.ExecuteOptions{})

			folderLoc := storage.IDLocation(folderID)
			rootLoc := storage.RootLocation()
			if _, err := dirs.ListDirectory(t.Context(), sid, rootLoc, directory.ListOptions{}); err != nil {
				t.Fatal(err)
			}
			if _, err := dirs.ListDirectory(t.Context(), sid, folderLoc, directory.ListOptions{ParentLocation: &rootLoc}); err != nil {
				t.Fatal(err)
			}
			prev, err := previewSvc.Preview(t.Context(), rename.PreviewRequest{
				StorageID:  sid,
				Location:   &folderLoc,
				FileIDs:    []string{"a"},
				TargetName: new("B"),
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

			_, err = execSvc.Execute(t.Context(), prev.PreviewID)
			if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.PreviewExpired {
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

	folderID := "folder"
	for _, unreadable := range []bool{false, true} {
		name := "recovered"
		if unreadable {
			name = "unreadable"
		}
		t.Run(name, func(t *testing.T) {
			srv := newMockDriveServer(t, []map[string]any{
				makeDriveFile(folderID, "Folder", &rootID, googledrive.FolderMIME, nil),
				makeDriveFile("a", "A", &folderID, "text/plain", nil),
				makeDriveFile("b", "B", &folderID, "text/plain", nil),
			}, true)
			drv := newTestDriver(func(r *http.Request) (*http.Response, error) {
				if unreadable && r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files/a" {
					return jsonResp(http.StatusNotFound, map[string]any{"error": map[string]any{"message": "not found"}}), nil
				}
				resp, err := srv.handle(r)
				if r.Method == http.MethodPatch && r.URL.Path == "/drive/v3/files/a" {
					_ = resp.Body.Close()
					return nil, errors.New("response lost after commit")
				}
				return resp, err
			}, nil, nil)

			sid, mgr, dirs := setupDriveServices(t, drv, false)
			store := rename.NewPreviewStore(rename.StoreOptions{})
			engine := mapEngine{names: map[string]string{"A": "AA", "B": "BB"}}
			previewSvc := rename.NewPreviewService(mgr, dirs, engine, store, rename.ServiceOptions{})
			execSvc := rename.NewExecuteService(mgr, dirs, store, previewSvc, scheduler.New(nil), rename.ExecuteOptions{})
			parent := storage.IDLocation(folderID)
			prev, err := previewSvc.Preview(t.Context(), rename.PreviewRequest{
				StorageID: sid, Location: &parent, FileIDs: []string{"a", "b"},
			})
			if err != nil || !prev.Valid {
				t.Fatalf("preview: %+v %v", prev, err)
			}
			res, err := execSvc.Execute(t.Context(), prev.PreviewID)
			if err != nil {
				t.Fatal(err)
			}
			want := []writePair{{fileID: "a", name: "AA"}}
			if unreadable {
				if res.Counts != (rename.ResultCounts{Unknown: 1, Skipped: 1}) ||
					res.Items[1].Details["reason"] != "RENAME_NOT_ATTEMPTED" {
					t.Fatalf("expected unknown and unattempted items: %+v", res)
				}
			} else {
				want = append(want, writePair{fileID: "b", name: "BB"})
				if res.Status != rename.ExecutionCompleted ||
					res.Items[0].CurrentFile == nil || res.Items[0].CurrentFile.Path != "Folder/AA" ||
					res.Items[1].CurrentFile == nil || res.Items[1].CurrentFile.Path != "Folder/BB" {
					t.Fatalf("expected both complete file results: %+v", res)
				}
			}
			if !slices.Equal(srv.writes, want) {
				t.Fatalf("PATCH attempts = %+v, want %+v", srv.writes, want)
			}
			prog, err := execSvc.Progress(prev.PreviewID)
			if err != nil || prog.Processed != 2 {
				t.Fatalf("unexpected progress: %+v %v", prog, err)
			}
		})
	}
}
