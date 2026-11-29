package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/folderpicker"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rules"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

func TestListFilesLocalContractAndValidation(t *testing.T) {
	s, mgr, _, localRoot := newTestServerWithPicker(t, io.Discard, false, nil)

	if err := os.MkdirAll(filepath.Join(localRoot, "sub", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localRoot, "IMG_1.jpg"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localRoot, "sub", "note.txt"), []byte("note"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Both root and /api routes serve POST /storages/{storage_id}/files/list with {}.
	for _, base := range []string{"", "/api"} {
		res := send(s, "POST", base+"/storages/default-local/files/list", `{}`, nil)
		if res.Code != 200 {
			t.Fatalf("POST %s/storages/default-local/files/list: %d %s", base, res.Code, res.Body)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(res.Body.Bytes(), &raw); err != nil {
			t.Fatal(err)
		}
		if string(raw["provider"]) != `"local"` ||
			string(raw["storage_id"]) != `"default-local"` ||
			string(raw["revision"]) != `1` ||
			string(raw["path"]) != `""` ||
			string(raw["parent_path"]) != `null` ||
			string(raw["location"]) != `{"kind":"root"}` ||
			string(raw["parent_location"]) != `null` ||
			string(raw["breadcrumbs"]) != `null` ||
			string(raw["directory_id"]) != `null` ||
			string(raw["drive_id"]) != `null` {
			t.Fatalf("unexpected root listing JSON: %s", res.Body)
		}
		var listing storage.DirectoryListing
		if err := json.Unmarshal(res.Body.Bytes(), &listing); err != nil {
			t.Fatal(err)
		}
		if len(listing.Items) != 2 || !listing.Items[0].IsDirectory || listing.Items[0].Name != "sub" || listing.Items[1].Name != "IMG_1.jpg" {
			t.Fatalf("unexpected items order: %+v", listing.Items)
		}
	}

	// Empty directory serializes items as [] (not null).
	emptyRes := send(s, "POST", "/api/storages/default-local/files/list", `{"location":{"kind":"path","value":"sub\\empty/"}}`, nil)
	if emptyRes.Code != 200 || !strings.Contains(emptyRes.Body.String(), `"items":[]`) ||
		!strings.Contains(emptyRes.Body.String(), `"parent_location":{"kind":"path","value":"sub"}`) ||
		!strings.Contains(emptyRes.Body.String(), `"location":{"kind":"path","value":"sub/empty"}`) {
		t.Fatalf("unexpected empty subdir response: %d %s", emptyRes.Code, emptyRes.Body)
	}

	// Unknown top-level properties are ignored per StorageListRequest baseline.
	extraRes := send(s, "POST", "/storages/default-local/files/list", `{"location":{"kind":"root"},"extra_ignored":123}`, nil)
	if extraRes.Code != 200 {
		t.Fatalf("expected unknown top-level field to be ignored: %d %s", extraRes.Code, extraRes.Body)
	}

	// Missing connection -> 404 CONNECTION_NOT_FOUND.
	missingRes := send(s, "POST", "/api/storages/nonexistent/files/list", `{}`, nil)
	if missingRes.Code != 404 || !strings.Contains(missingRes.Body.String(), string(fault.NotFound)) ||
		!strings.Contains(missingRes.Body.String(), `"CONNECTION_NOT_FOUND"`) {
		t.Fatalf("expected 404 for unknown connection: %d %s", missingRes.Code, missingRes.Body)
	}

	// Path traversal in location -> 422 VALIDATION_ERROR.
	traversalRes := send(s, "POST", "/api/storages/default-local/files/list", `{"location":{"kind":"path","value":"../outside"}}`, nil)
	if traversalRes.Code != 422 || !strings.Contains(traversalRes.Body.String(), string(fault.Validation)) {
		t.Fatalf("expected 422 VALIDATION_ERROR on traversal: %d %s", traversalRes.Code, traversalRes.Body)
	}

	// Request schema validation failures -> 422 REQUEST_VALIDATION_ERROR.
	for _, body := range []string{
		``,
		`null`,
		`{"location":null}`,
		`{"location":{"kind":"root","value":"x"}}`,
		`{"location":{"kind":"id","value":""}}`,
		`{"location":{"kind":"unknown"}}`,
		`{"refresh":"true"}`,
		`{"refresh":null}`,
		`{"reuse_ancestors":1}`,
		`{"parent_location":{"kind":"id","value":""}}`,
	} {
		res := send(s, "POST", "/api/storages/default-local/files/list", body, nil)
		if res.Code != 422 || !strings.Contains(res.Body.String(), string(fault.RequestValidation)) {
			t.Fatalf("body %q: expected 422 REQUEST_VALIDATION_ERROR, got %d %s", body, res.Code, res.Body)
		}
	}

	// Busy connection rejects refresh: true with 409 STORAGE_BUSY.
	guard, err := mgr.AcquireExecution("default-local", 1)
	if err != nil {
		t.Fatal(err)
	}
	busyRefresh := send(s, "POST", "/api/storages/default-local/files/list", `{"refresh":true}`, nil)
	busyCached := send(s, "POST", "/api/storages/default-local/files/list", `{"refresh":false}`, nil)
	guard.Release()
	if busyRefresh.Code != 409 || !strings.Contains(busyRefresh.Body.String(), string(fault.StorageBusy)) {
		t.Fatalf("busy refresh: expected 409 STORAGE_BUSY, got %d %s", busyRefresh.Code, busyRefresh.Body)
	}
	if busyCached.Code != 200 {
		t.Fatalf("busy cached read on local should succeed: %d %s", busyCached.Code, busyCached.Body)
	}
}

type recordingDirectoryService struct {
	lastStorageID string
	lastLocation  storage.Location
	lastOpts      directory.ListOptions
}

func (r *recordingDirectoryService) ListDirectory(
	_ context.Context,
	storageID string,
	loc storage.Location,
	opts directory.ListOptions,
) (storage.DirectoryListing, error) {
	r.lastStorageID = storageID
	r.lastLocation = loc
	r.lastOpts = opts
	rev := 1
	return storage.DirectoryListing{
		Provider:  "fixture",
		Path:      "",
		Items:     []storage.FileItem{},
		StorageID: &storageID,
		Revision:  &rev,
		Location:  &loc,
	}, nil
}

func TestListFilesModeAndParentLocationRouting(t *testing.T) {
	catalog, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}
	ruleRegistry, err := rules.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	logger := logging.New(io.Discard, false)
	mgr, err := storage.Bootstrap(catalog, statefile.New(filepath.Join(tmp, "settings.json"), logger), filepath.Join(tmp, "files"), storage.ManagerOptions{
		Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := &recordingDirectoryService{}
	picker := folderpicker.NewService(mgr, filepath.Join(tmp, "files"), nil)
	srv := New(origin, mgr, rec, ruleRegistry, picker, RenameServices{}, logger)

	cases := []struct {
		name       string
		body       string
		wantLoc    storage.Location
		wantMode   directory.Mode
		wantParent *storage.Location
	}{
		{
			name:     "default-cached",
			body:     `{}`,
			wantLoc:  storage.RootLocation(),
			wantMode: directory.ModeCached,
		},
		{
			name:     "refresh-false-ignores-reuse-ancestors",
			body:     `{"location":{"kind":"id","value":"f1"},"refresh":false,"reuse_ancestors":true,"parent_location":{"kind":"root"}}`,
			wantLoc:  storage.IDLocation("f1"),
			wantMode: directory.ModeCached,
			wantParent: func() *storage.Location {
				l := storage.RootLocation()
				return &l
			}(),
		},
		{
			name:     "refresh-true-live",
			body:     `{"location":{"kind":"id","value":"f1"},"refresh":true}`,
			wantLoc:  storage.IDLocation("f1"),
			wantMode: directory.ModeRefresh,
		},
		{
			name:     "refresh-true-reuse-ancestors-navigate",
			body:     `{"location":{"kind":"id","value":"f2"},"refresh":true,"reuse_ancestors":true,"parent_location":null}`,
			wantLoc:  storage.IDLocation("f2"),
			wantMode: directory.ModeNavigate,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := send(srv, "POST", "/api/storages/cloud-1/files/list", tc.body, nil)
			if res.Code != 200 {
				t.Fatalf("status=%d body=%s", res.Code, res.Body)
			}
			if rec.lastStorageID != "cloud-1" || rec.lastLocation != tc.wantLoc || rec.lastOpts.Mode != tc.wantMode {
				t.Fatalf("got storage=%s loc=%+v mode=%s, want cloud-1 %+v %s",
					rec.lastStorageID, rec.lastLocation, rec.lastOpts.Mode, tc.wantLoc, tc.wantMode)
			}
			if tc.wantParent == nil && rec.lastOpts.ParentLocation != nil {
				t.Fatalf("expected nil parent_location, got %+v", rec.lastOpts.ParentLocation)
			}
			if tc.wantParent != nil && (rec.lastOpts.ParentLocation == nil || *rec.lastOpts.ParentLocation != *tc.wantParent) {
				t.Fatalf("got parent=%+v, want %+v", rec.lastOpts.ParentLocation, tc.wantParent)
			}
		})
	}
}
