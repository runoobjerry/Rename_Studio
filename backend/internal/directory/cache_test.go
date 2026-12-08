package directory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/config"
	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(sec int64) *fakeClock {
	return &fakeClock{now: time.Unix(sec, 0).UTC()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func strPtr(s string) *string { return &s }

func boolPtr(b bool) *bool { return &b }

func locPtr(l storage.Location) *storage.Location { return &l }

func cacheListing(
	cache *Cache,
	storageID string,
	revision int,
	items []storage.FileItem,
	folders ...string,
) DirectoryKey {
	locations := make([]storage.Location, 0, 1+len(folders))
	locations = append(locations, storage.RootLocation())
	for _, folder := range folders {
		locations = append(locations, storage.IDLocation(folder))
	}
	names := append([]string{"Root"}, folders...)
	breadcrumbs := make([]storage.DirectoryBreadcrumb, len(locations))
	for i := range locations {
		breadcrumbs[i] = storage.DirectoryBreadcrumb{Name: names[i], Location: locations[i]}
	}
	dirID := "root-id"
	if len(folders) > 0 {
		dirID = folders[len(folders)-1]
	}
	var parentPath *string
	var parentLoc *storage.Location
	if len(folders) > 0 {
		pp := strings.Join(folders[:len(folders)-1], "/")
		parentPath = &pp
		pl := locations[len(locations)-2]
		parentLoc = &pl
	}
	loc := locations[len(locations)-1]
	listing := storage.DirectoryListing{
		RootID:         "root-id",
		Provider:       "fixture",
		Path:           strings.Join(folders, "/"),
		ParentPath:     parentPath,
		Items:          items,
		Location:       &loc,
		ParentLocation: parentLoc,
		Breadcrumbs:    breadcrumbs,
		DirectoryID:    &dirID,
	}
	key := DirectoryKey{StorageID: storageID, Revision: revision, Location: loc}
	cache.Put(key, listing, nil)
	return key
}

func makeItem(fileID string, parent storage.Location, isDir bool) storage.FileItem {
	return storage.FileItem{
		ID:             fileID,
		Name:           fileID,
		Path:           fileID,
		ParentPath:     "",
		IsDirectory:    isDir,
		ParentLocation: locPtr(parent),
	}
}

func TestPartialSuccessPreservesOnlyTrustworthyCaches(t *testing.T) {
	root := storage.RootLocation()
	cases := []struct {
		name           string
		observeFailure func(scope *RenameCacheScope)
		parentTrusted  bool
		outcomeUnknown bool
	}{
		{
			name: "rejected",
			observeFailure: func(scope *RenameCacheScope) {
				scope.ObserveError("folder", root, &fault.Error{Code: fault.Provider, Message: "Rejected"})
			},
			parentTrusted: true,
		},
		{
			name: "missing",
			observeFailure: func(scope *RenameCacheScope) {
				scope.ObserveError("folder", root, &fault.Error{Code: fault.NotFound, Message: "Gone"})
			},
			parentTrusted: false,
		},
		{
			name: "stale",
			observeFailure: func(scope *RenameCacheScope) {
				scope.ObserveError("folder", root, &fault.Error{
					Code:    fault.Provider,
					Message: "Changed",
					Details: map[string]any{"actual_name": "external"},
				})
			},
			parentTrusted: false,
		},
		{
			name: "unconfirmed-target",
			observeFailure: func(scope *RenameCacheScope) {
				scope.ObserveFile("folder", root, "folder", storage.RenameFile{
					ID:             "folder",
					Name:           "external",
					ParentLocation: locPtr(root),
					IsDirectory:    true,
				}, false)
			},
			parentTrusted: false,
		},
		{
			name: "unknown",
			observeFailure: func(scope *RenameCacheScope) {
				scope.ObserveError("folder", root, &fault.Error{
					Code:    fault.RenameOutcomeUnknown,
					Message: "Lost response",
				})
			},
			parentTrusted:  false,
			outcomeUnknown: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := NewCache(config.CacheSettings{}, CacheOptions{})
			source := makeItem("file", root, false)
			folder := makeItem("folder", root, true)

			parent := cacheListing(cache, "cloud", 1, []storage.FileItem{source, folder})
			descendant := cacheListing(cache, "cloud", 1, nil, "folder", "nested")
			unrelated := cacheListing(cache, "cloud", 1, nil, "other")
			oldRevision := cacheListing(cache, "cloud", 2, []storage.FileItem{source, folder})
			otherStorage := cacheListing(cache, "other", 1, []storage.FileItem{source, folder})

			scope := NewRenameCacheScope("folder")
			renamed := source.ToRenameFile()
			renamed.Name = "new"
			scope.ObserveFile("file", root, "file", renamed, true)
			tc.observeFailure(scope)

			cache.FinishRename("cloud", 1, scope)

			if tc.parentTrusted {
				got, ok := cache.Get(parent)
				if !ok {
					t.Fatalf("expected parent cache to remain valid")
				}
				names := []string{got.Items[0].Name, got.Items[1].Name}
				if !slices.Equal(names, []string{"new", "folder"}) {
					t.Fatalf("unexpected patched item names: %v", names)
				}
				if _, ok := cache.Get(descendant); !ok {
					t.Fatalf("expected descendant cache to remain valid")
				}
				if cache.Ancestor("cloud", 1, "folder", false) == nil {
					t.Fatalf("expected folder ancestor index to remain valid")
				}
			} else {
				if _, ok := cache.Get(parent); ok {
					t.Fatalf("expected parent cache to be invalidated")
				}
				if _, ok := cache.Get(descendant); ok {
					t.Fatalf("expected descendant cache to be invalidated")
				}
				if cache.Ancestor("cloud", 1, "folder", false) != nil {
					t.Fatalf("expected folder ancestor index to be removed")
				}
			}

			if _, ok := cache.Get(oldRevision); ok {
				t.Fatalf("expected stale revision parent to be removed")
			}
			_, unrelatedOK := cache.Get(unrelated)
			if unrelatedOK == tc.outcomeUnknown {
				t.Fatalf("unrelated cache presence=%v, want %v", unrelatedOK, !tc.outcomeUnknown)
			}
			if _, ok := cache.Get(otherStorage); !ok {
				t.Fatalf("expected other storage cache to remain untouched")
			}
		})
	}
}

func TestOriginalFolderIdentityInvalidatesSubtreeWhenResultTypeDisagrees(t *testing.T) {
	cache := NewCache(config.CacheSettings{}, CacheOptions{})
	root := storage.RootLocation()
	source := makeItem("folder", root, true)
	parent := cacheListing(cache, "cloud", 1, []storage.FileItem{source})
	descendant := cacheListing(cache, "cloud", 1, nil, "folder", "nested")

	scope := NewRenameCacheScope("folder")
	renamed := source.ToRenameFile()
	renamed.Name = "new"
	renamed.IsDirectory = false
	scope.ObserveFile("folder", root, "folder", renamed, true)

	cache.FinishRename("cloud", 1, scope)

	if _, ok := cache.Get(parent); ok {
		t.Fatalf("expected parent cache to be invalidated on type disagreement")
	}
	if _, ok := cache.Get(descendant); ok {
		t.Fatalf("expected descendant cache to be invalidated")
	}
	if cache.Ancestor("cloud", 1, "folder", false) != nil {
		t.Fatalf("expected ancestor index for folder to be cleared")
	}
}

func TestUnsafePatchInvalidatesAffectedParent(t *testing.T) {
	otherLoc := storage.IDLocation("other")
	cases := []struct {
		name       string
		parentLoc  *storage.Location
		otherEvict bool
	}{
		{name: "missing-parent", parentLoc: nil, otherEvict: false},
		{name: "moved-parent", parentLoc: &otherLoc, otherEvict: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := NewCache(config.CacheSettings{}, CacheOptions{})
			root := storage.RootLocation()
			source := makeItem("file", root, false)
			parent := cacheListing(cache, "cloud", 1, []storage.FileItem{source})
			other := cacheListing(cache, "cloud", 1, nil, "other")

			scope := NewRenameCacheScope()
			renamed := source.ToRenameFile()
			renamed.Name = "new"
			renamed.ParentLocation = tc.parentLoc
			scope.ObserveFile("file", root, "file", renamed, true)

			cache.FinishRename("cloud", 1, scope)

			if _, ok := cache.Get(parent); ok {
				t.Fatalf("expected parent to be invalidated")
			}
			_, otherPresent := cache.Get(other)
			if otherPresent == tc.otherEvict {
				t.Fatalf("other present=%v, want %v", otherPresent, !tc.otherEvict)
			}
		})
	}
}

func TestRootAliasPatchPreservesConfirmedIdentityCanListChildrenAndOriginalDeadline(t *testing.T) {
	clock := newFakeClock(10)
	cache := NewCache(config.CacheSettings{}, CacheOptions{Now: clock.Now})
	root := storage.RootLocation()
	source := makeItem("old-id", root, false)
	source.CanListChildren = boolPtr(true)
	parent := cacheListing(cache, "cloud", 1, []storage.FileItem{source})

	deadline, ok := cache.ExpiresAt(parent)
	if !ok {
		t.Fatalf("expected deadline for cached parent")
	}

	clock.Set(time.Unix(20, 0).UTC())
	scope := NewRenameCacheScope()
	scope.ObserveFile("old-id", storage.IDLocation("root-id"), "old-id", storage.RenameFile{
		ID:             "new-id",
		Name:           "new",
		ParentLocation: locPtr(root),
		IsDirectory:    false,
	}, true)

	cache.FinishRename("cloud", 1, scope)

	got, ok := cache.Get(parent)
	if !ok || len(got.Items) != 1 {
		t.Fatalf("expected patched parent listing, got ok=%v len=%d", ok, len(got.Items))
	}
	cur := got.Items[0]
	if cur.ID != "new-id" || cur.Name != "new" || cur.Path != "new" || cur.ParentPath != "" {
		t.Fatalf("unexpected patched item: %+v", cur)
	}
	if cur.CanListChildren == nil || !*cur.CanListChildren {
		t.Fatalf("expected CanListChildren to be preserved across RenameFile patch")
	}
	gotDeadline, ok := cache.ExpiresAt(parent)
	if !ok || !gotDeadline.Equal(deadline) {
		t.Fatalf("deadline changed: got %v, want %v", gotDeadline, deadline)
	}

	// Exact boundary expiration clears both listing and ancestor index.
	clock.Set(deadline)
	if _, ok := cache.Get(parent); ok {
		t.Fatalf("expected listing to expire at exact deadline")
	}
	if cache.Ancestor("cloud", 1, "", true) != nil {
		t.Fatalf("expected root ancestor to expire at exact deadline")
	}
}

func TestExpiredEntriesArePurgedBeforeLRUEviction(t *testing.T) {
	clock := newFakeClock(100)
	cache := NewCache(config.CacheSettings{
		TTL:        600,
		EmptyTTL:   10,
		MaxEntries: 2,
	}, CacheOptions{Now: clock.Now})

	root := storage.RootLocation()
	nonEmpty := cacheListing(cache, "cloud", 1, []storage.FileItem{makeItem("f", root, false)}, "a")
	empty := cacheListing(cache, "cloud", 1, nil, "b")

	// Advance past empty TTL (10s), but before non-empty TTL (600s).
	clock.Advance(10 * time.Second)
	// Inserting "c" should purge expired "b" first instead of evicting live "a".
	third := cacheListing(cache, "cloud", 1, nil, "c")

	if _, ok := cache.Get(nonEmpty); !ok {
		t.Fatalf("live entry 'a' should not be evicted when expired 'b' can be purged")
	}
	if _, ok := cache.Get(empty); ok {
		t.Fatalf("expired entry 'b' should have been purged")
	}
	if _, ok := cache.Get(third); !ok {
		t.Fatalf("newly inserted entry 'c' should be present")
	}
	if cache.Ancestor("cloud", 1, "b", false) != nil {
		t.Fatalf("expired entry 'b' should be unindexed from ancestors")
	}
	if cache.Ancestor("cloud", 1, "a", false) == nil || cache.Ancestor("cloud", 1, "c", false) == nil {
		t.Fatalf("live entries 'a' and 'c' should remain indexed in ancestors")
	}
}

func TestAncestorReturnsNewestRecordedPrefix(t *testing.T) {
	clock := newFakeClock(100)
	cache := NewCache(config.CacheSettings{TTL: 600, EmptyTTL: 30, MaxEntries: 10}, CacheOptions{Now: clock.Now})

	cacheListing(cache, "cloud", 1, nil, "parent", "old-child")
	clock.Advance(5 * time.Second)
	cacheListing(cache, "cloud", 1, nil, "parent", "new-child")

	anc := cache.Ancestor("cloud", 1, "parent", false)
	if anc == nil || len(anc.Chain) != 2 {
		t.Fatalf("expected 2-node ancestry prefix, got %+v", anc)
	}
	wantExpiry := time.Unix(105+30, 0).UTC()
	if anc.ExpiresAt == nil || !anc.ExpiresAt.Equal(wantExpiry) {
		t.Fatalf("expected newest entry expiry %v, got %v", wantExpiry, anc.ExpiresAt)
	}
}

func TestReconcileRefreshDetectsMovedAncestorsAndRootChanges(t *testing.T) {
	cache := NewCache(config.CacheSettings{}, CacheOptions{})
	cacheListing(cache, "cloud", 1, nil)
	cacheListing(cache, "cloud", 1, nil, "a")
	cacheListing(cache, "cloud", 1, nil, "b")
	cacheListing(cache, "cloud", 1, nil, "a", "child")

	// Live refresh reports "child" moved under "b" with a new name.
	loc := storage.IDLocation("child")
	parentLoc := storage.IDLocation("b")
	moved := storage.DirectoryListing{
		RootID:         "root-id",
		Provider:       "fixture",
		Path:           "b/child-renamed",
		ParentPath:     strPtr("b"),
		Items:          []storage.FileItem{},
		Location:       &loc,
		ParentLocation: &parentLoc,
		DirectoryID:    strPtr("child"),
		Breadcrumbs: []storage.DirectoryBreadcrumb{
			{Name: "Root", Location: storage.RootLocation()},
			{Name: "b", Location: storage.IDLocation("b")},
			{Name: "child-renamed", Location: loc},
		},
	}

	if !cache.ReconcileRefresh(DirectoryKey{"cloud", 1, loc}, moved) {
		t.Fatalf("expected move/rename to trigger reconciliation invalidation")
	}
	if _, ok := cache.Get(DirectoryKey{"cloud", 1, storage.IDLocation("a")}); ok {
		t.Fatalf("old parent 'a' should be invalidated")
	}
	if _, ok := cache.Get(DirectoryKey{"cloud", 1, storage.IDLocation("b")}); ok {
		t.Fatalf("new parent 'b' should be invalidated")
	}
	if _, ok := cache.Get(DirectoryKey{"cloud", 1, loc}); ok {
		t.Fatalf("moved folder 'child' should be invalidated")
	}
	if _, ok := cache.Get(DirectoryKey{"cloud", 1, storage.RootLocation()}); !ok {
		t.Fatalf("unrelated root should remain cached")
	}

	// Drive ID mismatch on root invalidates the entire storage.
	rootLoc := storage.RootLocation()
	differentDrive := storage.DirectoryListing{
		RootID:      "root-id",
		Provider:    "fixture",
		Path:        "",
		Items:       []storage.FileItem{},
		Location:    &rootLoc,
		DirectoryID: strPtr("root-id"),
		DriveID:     strPtr("drive-2"),
		Breadcrumbs: []storage.DirectoryBreadcrumb{{Name: "Root", Location: rootLoc}},
	}
	if !cache.ReconcileRefresh(DirectoryKey{"cloud", 1, rootLoc}, differentDrive) {
		t.Fatalf("expected drive mismatch to invalidate storage")
	}
	if _, ok := cache.Get(DirectoryKey{"cloud", 1, rootLoc}); ok {
		t.Fatalf("expected root to be invalidated on drive mismatch")
	}
}

func TestResolveAncestryPrefixReuseAndConflicts(t *testing.T) {
	root := storage.DirectoryMetadata{ID: "root-id", Name: "Root", DriveID: strPtr("drive-1")}
	parent := storage.DirectoryMetadata{ID: "parent-id", Name: "Parent", ParentID: strPtr("root-id"), DriveID: strPtr("drive-1")}
	child := storage.DirectoryMetadata{ID: "child-id", Name: "Child", ParentID: strPtr("parent-id"), DriveID: strPtr("drive-1")}

	loads := 0
	load := func(_ context.Context, id string) (storage.DirectoryMetadata, error) {
		loads++
		if id == "parent-id" {
			return parent, nil
		}
		return storage.DirectoryMetadata{}, errors.New("unexpected load")
	}

	// With cached prefix for parent-id, ResolveAncestry does zero remote parent loads.
	lookup := func(id string, isRoot bool) *storage.DirectoryAncestry {
		if !isRoot && id == "parent-id" {
			return &storage.DirectoryAncestry{
				Chain: []storage.DirectoryAncestryNode{
					{ID: "root-id", Name: "Root"},
					{ID: "parent-id", Name: "Parent"},
				},
				DriveID: strPtr("drive-1"),
			}
		}
		return nil
	}
	ancestry, err := storage.ResolveAncestry(context.Background(), child, root, load, lookup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if loads != 0 {
		t.Fatalf("expected 0 remote loads when prefix cached, got %d", loads)
	}
	wantChain := []storage.DirectoryAncestryNode{
		{ID: "root-id", Name: "Root"},
		{ID: "parent-id", Name: "Parent"},
		{ID: "child-id", Name: "Child"},
	}
	if !slices.Equal(ancestry.Chain, wantChain) {
		t.Fatalf("unexpected chain: %+v", ancestry.Chain)
	}

	// Cycle detection raises ErrDirectoryMetadataConflict.
	cyclic := storage.DirectoryMetadata{ID: "a", Name: "A", ParentID: strPtr("b"), DriveID: strPtr("drive-1")}
	_, err = storage.ResolveAncestry(context.Background(), cyclic, root, func(_ context.Context, id string) (storage.DirectoryMetadata, error) {
		return storage.DirectoryMetadata{ID: "b", Name: "B", ParentID: strPtr("a"), DriveID: strPtr("drive-1")}, nil
	}, nil)
	if !errors.Is(err, storage.ErrDirectoryMetadataConflict) {
		t.Fatalf("expected ErrDirectoryMetadataConflict on cycle, got %v", err)
	}

	// Cross-drive detection raises ErrDirectoryMetadataConflict.
	crossDrive := storage.DirectoryMetadata{ID: "x", Name: "X", ParentID: strPtr("root-id"), DriveID: strPtr("drive-2")}
	_, err = storage.ResolveAncestry(context.Background(), crossDrive, root, load, nil)
	if !errors.Is(err, storage.ErrDirectoryMetadataConflict) {
		t.Fatalf("expected ErrDirectoryMetadataConflict on cross-drive, got %v", err)
	}

	// Missing parent detection raises ErrDirectoryMetadataConflict.
	orphan := storage.DirectoryMetadata{ID: "orphan", Name: "Orphan", DriveID: strPtr("drive-1")}
	_, err = storage.ResolveAncestry(context.Background(), orphan, root, load, nil)
	if !errors.Is(err, storage.ErrDirectoryMetadataConflict) {
		t.Fatalf("expected ErrDirectoryMetadataConflict on missing parent, got %v", err)
	}
}

func TestPathAddressedDirectoryCacheInvalidationAndPatching(t *testing.T) {
	clk := newFakeClock(1000)
	cache := NewCache(config.CacheSettings{TTL: 600, EmptyTTL: 30, MaxEntries: 16}, CacheOptions{Now: clk.Now})

	putPath := func(rel string, items []storage.FileItem) DirectoryKey {
		loc := storage.RootLocation()
		var parentPath *string
		var parentLoc *storage.Location
		if rel != "" {
			loc = storage.PathLocation(rel)
			idx := strings.LastIndex(rel, "/")
			if idx < 0 {
				pp := ""
				parentPath = &pp
				pl := storage.RootLocation()
				parentLoc = &pl
			} else {
				pp := rel[:idx]
				parentPath = &pp
				pl := storage.PathLocation(pp)
				parentLoc = &pl
			}
		}
		key := DirectoryKey{StorageID: "bd-1", Revision: 1, Location: loc}
		cache.Put(key, storage.DirectoryListing{
			Provider:       "baidu_netdisk",
			Path:           rel,
			ParentPath:     parentPath,
			Location:       &loc,
			ParentLocation: parentLoc,
			Items:          items,
		}, nil)
		return key
	}

	rootKey := putPath("", []storage.FileItem{
		{ID: "1", Name: "photos", Path: "photos", IsDirectory: true, Location: locPtr(storage.PathLocation("photos")), ParentLocation: locPtr(storage.RootLocation())},
		{ID: "2", Name: "docs", Path: "docs", IsDirectory: true, Location: locPtr(storage.PathLocation("docs")), ParentLocation: locPtr(storage.RootLocation())},
	})
	photosKey := putPath("photos", []storage.FileItem{
		{
			RenameResource: storage.RenameResource{ID: "10"},
			RenameParent:   storage.RenameResource{ID: "/photos"},
			ID:             "10",
			Name:           "old.jpg",
			Path:           "photos/old.jpg",
			ParentPath:     "photos",
			IsDirectory:    false,
			Location:       locPtr(storage.PathLocation("photos/old.jpg")),
			ParentLocation: locPtr(storage.PathLocation("photos")),
		},
	})
	nestedKey := putPath("photos/2026", []storage.FileItem{})
	docsKey := putPath("docs", []storage.FileItem{})

	// File rename patches the path-addressed parent listing in place without clearing sibling directories.
	fileScope := NewRenameCacheScope()
	fileScope.ObserveFile("10", storage.PathLocation("photos"), "old.jpg", storage.RenameFile{
		ID:             "10",
		Name:           "new.jpg",
		Path:           strPtr("photos/new.jpg"),
		ParentPath:     strPtr("photos"),
		IsDirectory:    false,
		Location:       locPtr(storage.PathLocation("photos/new.jpg")),
		ParentLocation: locPtr(storage.PathLocation("photos")),
	}, true)
	cache.FinishRename("bd-1", 1, fileScope)

	patched, ok := cache.Get(photosKey)
	if !ok || len(patched.Items) != 1 || patched.Items[0].Name != "new.jpg" || patched.Items[0].Path != "photos/new.jpg" {
		t.Fatalf("expected patched photos listing, got ok=%v listing=%+v", ok, patched)
	}
	if patched.Items[0].RenameResource != (storage.RenameResource{ID: "10"}) ||
		patched.Items[0].RenameParent != (storage.RenameResource{ID: "/photos"}) {
		t.Fatalf("expected patched item to preserve RenameResource and RenameParent, got %+v", patched.Items[0])
	}
	if _, ok := cache.Get(docsKey); !ok {
		t.Fatal("expected unrelated docs listing to remain cached")
	}

	// Invalidating a path directory removes itself, descendants, and parent, while keeping unrelated paths.
	cache.InvalidateDirectory(photosKey, nil)
	if _, ok := cache.Get(photosKey); ok {
		t.Fatal("expected photos listing invalidated")
	}
	if _, ok := cache.Get(nestedKey); ok {
		t.Fatal("expected nested photos/2026 listing invalidated")
	}
	if _, ok := cache.Get(rootKey); ok {
		t.Fatal("expected parent root listing invalidated")
	}
	if _, ok := cache.Get(docsKey); !ok {
		t.Fatal("expected unrelated docs listing preserved after photos invalidation")
	}
}
