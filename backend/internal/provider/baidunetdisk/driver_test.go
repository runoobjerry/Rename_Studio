package baidunetdisk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

type stubTokens struct {
	tokens []string
	calls  atomic.Int32
	forced atomic.Int32
}

func (s *stubTokens) AccessToken(_ context.Context, forceRefresh bool) (string, error) {
	idx := int(s.calls.Add(1)) - 1
	if forceRefresh {
		s.forced.Add(1)
	}
	if len(s.tokens) == 0 {
		return "fixture-token", nil
	}
	if idx >= len(s.tokens) {
		return s.tokens[len(s.tokens)-1], nil
	}
	return s.tokens[idx], nil
}

func TestDriverReadDirectoryPaginationAndSorting(t *testing.T) {
	var listCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != UserAgent {
			t.Errorf("missing User-Agent header: %q", r.Header.Get("User-Agent"))
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected Authorization header: %q", r.Header.Get("Authorization"))
		}
		q := r.URL.Query()
		if q.Get("method") != "list" || q.Get("access_token") != "fixture-token" {
			t.Fatalf("unexpected list query: %v", q)
		}
		listCalls.Add(1)
		switch q.Get("dir") {
		case "/":
			switch q.Get("start") {
			case "0":
				_, _ = w.Write([]byte(`{"errno":0,"list":[
					{"fs_id":101,"path":"/b.txt","server_filename":"b.txt","isdir":0,"size":20,"server_mtime":1700000000},
					{"fs_id":102,"path":"/Docs","server_filename":"Docs","isdir":1,"size":0,"server_mtime":1700000010}
				]}`))
			case "2":
				_, _ = w.Write([]byte(`{"errno":0,"list":[
					{"fs_id":103,"path":"/a.txt","server_filename":"a.txt","isdir":0,"size":10,"server_mtime":1700000020}
				]}`))
			default:
				t.Fatalf("unexpected start offset: %s", q.Get("start"))
			}
		case "/Docs/2026":
			_, _ = w.Write([]byte(`{"errno":0,"list":[]}`))
		default:
			t.Fatalf("unexpected dir: %s", q.Get("dir"))
		}
	}))
	defer srv.Close()

	drv := NewDriver(&stubTokens{}, DriverOptions{
		APIRoot:       srv.URL,
		ListPageLimit: 2,
		HTTPClient:    srv.Client(),
	})

	listing, err := drv.ReadDirectory(t.Context(), storage.RootLocation(), storage.DirectoryReadOptions{})
	if err != nil {
		t.Fatalf("ReadDirectory root failed: %v", err)
	}
	if listCalls.Load() != 2 || listing.Path != "" || listing.ParentPath != nil || listing.ParentLocation != nil ||
		listing.Location == nil || listing.Location.Kind != storage.LocationRoot {
		t.Fatalf("unexpected root listing header: calls=%d listing=%+v", listCalls.Load(), listing)
	}
	if len(listing.Items) != 3 ||
		listing.Items[0].ID != "102" || !listing.Items[0].IsDirectory || listing.Items[0].Size != nil ||
		listing.Items[1].ID != "103" || listing.Items[1].Name != "a.txt" ||
		listing.Items[2].ID != "101" || listing.Items[2].Name != "b.txt" {
		t.Fatalf("unexpected sorted items: %+v", listing.Items)
	}
	if listing.Items[0].Location == nil || *listing.Items[0].Location != storage.PathLocation("Docs") ||
		listing.Items[0].ParentLocation == nil || *listing.Items[0].ParentLocation != storage.RootLocation() {
		t.Fatalf("unexpected item locations: %+v", listing.Items[0])
	}

	sub, err := drv.ReadDirectory(t.Context(), storage.PathLocation("Docs/2026"), storage.DirectoryReadOptions{})
	if err != nil {
		t.Fatalf("ReadDirectory subdir failed: %v", err)
	}
	if sub.Path != "Docs/2026" || sub.ParentPath == nil || *sub.ParentPath != "Docs" ||
		sub.ParentLocation == nil || *sub.ParentLocation != storage.PathLocation("Docs") || len(sub.Items) != 0 {
		t.Fatalf("unexpected subdir listing: %+v", sub)
	}

	// Rejects LocationID.
	_, err = drv.ReadDirectory(t.Context(), storage.IDLocation("102"), storage.DirectoryReadOptions{})
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.Validation {
		t.Fatalf("expected VALIDATION_ERROR for LocationID, got %v", err)
	}
}

func TestDriverReadDirectoryDetectsDuplicateFSIDAcrossPages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("start") {
		case "0":
			_, _ = w.Write([]byte(`{"errno":0,"list":[
				{"fs_id":1,"path":"/a.txt","server_filename":"a.txt","isdir":0,"size":1},
				{"fs_id":2,"path":"/b.txt","server_filename":"b.txt","isdir":0,"size":2}
			]}`))
		case "2":
			_, _ = w.Write([]byte(`{"errno":0,"list":[
				{"fs_id":2,"path":"/b.txt","server_filename":"b.txt","isdir":0,"size":2}
			]}`))
		}
	}))
	defer srv.Close()

	drv := NewDriver(&stubTokens{}, DriverOptions{
		APIRoot:       srv.URL,
		ListPageLimit: 2,
		HTTPClient:    srv.Client(),
	})
	_, err := drv.ReadDirectory(t.Context(), storage.RootLocation(), storage.DirectoryReadOptions{})
	if !errors.Is(err, storage.ErrDirectoryMetadataConflict) {
		t.Fatalf("expected ErrDirectoryMetadataConflict on duplicate fs_id, got %v", err)
	}
}

func TestDriverGetMetadataManyChunkingOrderAndNotFound(t *testing.T) {
	var batchCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("method") != "filemetas" {
			t.Fatalf("unexpected method: %s", q.Get("method"))
		}
		var ids []int64
		if err := json.Unmarshal([]byte(q.Get("fsids")), &ids); err != nil {
			t.Fatalf("invalid fsids param: %v", err)
		}
		if len(ids) > FileMetasBatchSize {
			t.Fatalf("batch size exceeded %d: got %d", FileMetasBatchSize, len(ids))
		}
		batchCount.Add(1)
		list := make([]baiduFileMeta, 0, len(ids))
		for _, id := range ids {
			if id == 999999 {
				continue
			}
			isDir := 0
			if id == 1 {
				isDir = 1
			}
			list = append(list, baiduFileMeta{
				FSID:        id,
				Path:        fmt.Sprintf("/dir/item-%d", id),
				Filename:    fmt.Sprintf("item-%d", id),
				IsDir:       isDir,
				Size:        id * 10,
				ServerMtime: 1700000000,
			})
		}
		_ = json.NewEncoder(w).Encode(fileMetasResponse{List: list})
	}))
	defer srv.Close()

	drv := NewDriver(&stubTokens{}, DriverOptions{
		APIRoot:    srv.URL,
		HTTPClient: srv.Client(),
	})

	reqIDs := make([]string, 0, 105)
	for i := 105; i >= 1; i-- {
		reqIDs = append(reqIDs, strconv.Itoa(i))
	}
	items, err := drv.GetMetadataMany(t.Context(), reqIDs)
	if err != nil {
		t.Fatalf("GetMetadataMany failed: %v", err)
	}
	if batchCount.Load() != 2 || len(items) != 105 || items[0].ID != "105" || items[104].ID != "1" || !items[104].IsDirectory {
		t.Fatalf("unexpected chunked metadata result: batches=%d len=%d first=%+v last=%+v",
			batchCount.Load(), len(items), items[0], items[104])
	}

	// Missing fs_id returns errno: 0 + empty list -> NOT_FOUND.
	_, err = drv.GetMetadata(t.Context(), "999999")
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.NotFound {
		t.Fatalf("expected NOT_FOUND for missing fs_id, got %v", err)
	}

	// Non-numeric ID rejected before network call.
	_, err = drv.GetMetadata(t.Context(), "not-a-number")
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.Validation {
		t.Fatalf("expected VALIDATION_ERROR for non-numeric fs_id, got %v", err)
	}
}

func TestDriverRenameItemAndRenameSingle(t *testing.T) {
	var filemetasCalls atomic.Int32
	var renameCalls atomic.Int32
	currentName := "old.txt"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/xpan/multimedia":
			filemetasCalls.Add(1)
			_ = json.NewEncoder(w).Encode(fileMetasResponse{
				List: []baiduFileMeta{{
					FSID:        500,
					Path:        "/work/" + currentName,
					Filename:    currentName,
					IsDir:       0,
					Size:        42,
					ServerMtime: 1700000100,
				}},
			})
		case "/xpan/file":
			if q.Get("method") != "filemanager" || q.Get("opera") != "rename" {
				t.Fatalf("unexpected filemanager query: %v", q)
			}
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm: %v", err)
			}
			if r.PostForm.Get("async") != "0" || r.PostForm.Get("ondup") != "fail" {
				t.Fatalf("unexpected filemanager form: %v", r.PostForm)
			}
			var entries []fileManagerRenameEntry
			if err := json.Unmarshal([]byte(r.PostForm.Get("filelist")), &entries); err != nil || len(entries) != 1 {
				t.Fatalf("unexpected filelist: %q err=%v", r.PostForm.Get("filelist"), err)
			}
			n := renameCalls.Add(1)
			switch entries[0].NewName {
			case "conflict.txt":
				_, _ = w.Write([]byte(`{"errno":12,"info":[{"path":"/work/old.txt","errno":-8}]}`))
			case "async.txt":
				_, _ = w.Write([]byte(`{"errno":0,"taskid":88888,"info":[]}`))
			case "refresh.txt":
				if n == 1 || q.Get("access_token") == "expired-tok" {
					_, _ = w.Write([]byte(`{"errno":111}`))
					return
				}
				currentName = entries[0].NewName
				_, _ = w.Write([]byte(`{"errno":0,"info":[{"path":"/work/old.txt","errno":0}]}`))
			default:
				currentName = entries[0].NewName
				_, _ = w.Write([]byte(`{"errno":0,"info":[{"path":"/work/old.txt","errno":0}]}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tokens := &stubTokens{tokens: []string{"expired-tok", "fresh-tok"}}
	drv := NewDriver(tokens, DriverOptions{
		APIRoot:    srv.URL,
		HTTPClient: srv.Client(),
	})

	// Batch RenameItem: retries after errno 111 token refresh, does NOT issue extra filemetas call.
	source := toFileItem(500, "old.txt", "work/old.txt", false, 42, 1700000100)
	updated, err := drv.RenameItem(t.Context(), source, "refresh.txt")
	if err != nil {
		t.Fatalf("RenameItem failed: %v", err)
	}
	if tokens.forced.Load() != 1 || filemetasCalls.Load() != 0 {
		t.Fatalf("expected 1 forced refresh and 0 filemetas calls, got forced=%d metas=%d",
			tokens.forced.Load(), filemetasCalls.Load())
	}
	if updated.ID != "500" || updated.Name != "refresh.txt" || updated.Path != "work/refresh.txt" ||
		updated.Location == nil || *updated.Location != storage.PathLocation("work/refresh.txt") {
		t.Fatalf("unexpected updated item: %+v", updated)
	}

	// Conflict errno 12 + inner -8 -> RENAME_CONFLICT.
	_, err = drv.RenameItem(t.Context(), source, "conflict.txt")
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.RenameConflict {
		t.Fatalf("expected RENAME_CONFLICT, got %v", err)
	}

	// Async taskid -> RENAME_OUTCOME_UNKNOWN with ErrWriteMayStillCommit.
	_, err = drv.RenameItem(t.Context(), source, "async.txt")
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.RenameOutcomeUnknown || !errors.Is(err, fault.ErrWriteMayStillCommit) {
		t.Fatalf("expected RENAME_OUTCOME_UNKNOWN wrapping ErrWriteMayStillCommit, got %v", err)
	}

	// RenameSingle: resolves current path via filemetas, renames, then confirms via filemetas.
	currentName = "old.txt"
	confirmed, err := drv.RenameSingle(t.Context(), "500", "single.txt")
	if err != nil {
		t.Fatalf("RenameSingle failed: %v", err)
	}
	if filemetasCalls.Load() != 2 || confirmed.ID != "500" || confirmed.Name != "single.txt" ||
		confirmed.Path == nil || *confirmed.Path != "work/single.txt" {
		t.Fatalf("unexpected RenameSingle result: metas=%d file=%+v", filemetasCalls.Load(), confirmed)
	}
}

func TestNameValidationAndNormalization(t *testing.T) {
	drv := NewDriver(&stubTokens{}, DriverOptions{})
	if drv.NormalizeName("Report.TXT") != drv.NormalizeName("report.txt") {
		t.Fatal("expected case-insensitive normalization")
	}

	sample := toFileItem(1, "old.txt", "folder/old.txt", false, 1, 1)
	if drv.ValidateTargetName(sample, "新名称 01.txt") != nil {
		t.Fatal("expected valid filename to pass")
	}
	for _, tc := range []struct {
		name   string
		reason string
	}{
		{"", "NAME_EMPTY"},
		{"   ", "NAME_EMPTY"},
		{".", "NAME_DOT_SEGMENT"},
		{"..", "NAME_DOT_SEGMENT"},
		{"bad\x00name", "NAME_NULL_CHARACTER"},
		{"bad/name", "NAME_INVALID_CHARACTERS"},
		{"bad:name", "NAME_INVALID_CHARACTERS"},
		{"trail ", "NAME_INVALID_ENDING"},
		{"trail.", "NAME_INVALID_ENDING"},
		{strings.Repeat("a", 256), "NAME_TOO_LONG"},
	} {
		issue := drv.ValidateTargetName(sample, tc.name)
		if issue == nil || issue.Reason != tc.reason {
			t.Fatalf("ValidateTargetName(%q): got %+v, want reason %q", tc.name, issue, tc.reason)
		}
	}

	deep := toFileItem(2, "x.txt", strings.Repeat("d/", 490)+"x.txt", false, 1, 1)
	if issue := drv.ValidateTargetName(deep, strings.Repeat("a", 30)); issue == nil || issue.Reason != "BAIDU_NETDISK_PATH_TOO_LONG" {
		t.Fatalf("expected BAIDU_NETDISK_PATH_TOO_LONG, got %+v", issue)
	}

	rootItem := storage.FileItem{ID: "0", Name: "", Path: ""}
	if issue := drv.ValidateTargetName(rootItem, "renamed"); issue == nil || issue.Reason != "ROOT_RENAME_UNSUPPORTED" {
		t.Fatalf("expected ROOT_RENAME_UNSUPPORTED, got %+v", issue)
	}
}
