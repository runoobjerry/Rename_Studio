package rename

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

// stableDriver simulates a cloud-like provider with opaque IDs, exact case
// comparison and fault injection.
type stableDriver struct {
	mu                sync.Mutex
	providerType      string
	items             map[string]storage.FileItem
	order             []string
	writes            []storage.RenameRequest
	loseResponse      bool
	unreadableAfter   bool
	overrideConfirmed map[string]string
	dirID             string
	listCalls         int
	verifyCalls       int
}

func newStableDriver(names map[string]string) *stableDriver {
	d := &stableDriver{
		providerType:      "stable",
		items:             make(map[string]storage.FileItem, len(names)),
		overrideConfirmed: make(map[string]string),
		dirID:             "directory",
	}
	keys := slices.Sorted(maps.Keys(names))
	d.order = keys
	for _, id := range keys {
		name := names[id]
		d.items[id] = storage.FileItem{
			ID:             id,
			Name:           name,
			Path:           "display/" + name,
			ParentPath:     "display",
			IsDirectory:    false,
			Location:       new(storage.IDLocation(id)),
			ParentLocation: new(storage.RootLocation()),
		}
	}
	return d
}

func (d *stableDriver) ProviderType() string { return d.providerType }

func (d *stableDriver) ReadDirectory(ctx context.Context, loc storage.Location, opts storage.DirectoryReadOptions) (storage.DirectoryListing, error) {
	if err := ctx.Err(); err != nil {
		return storage.DirectoryListing{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.listCalls++
	if opts.Verify {
		d.verifyCalls++
	}
	items := make([]storage.FileItem, 0, len(d.order))
	for _, id := range d.order {
		if item, ok := d.items[id]; ok {
			items = append(items, storage.CloneFileItem(item))
		}
	}
	rootLoc := storage.RootLocation()
	dirID := d.dirID
	return storage.DirectoryListing{
		RootID:      dirID,
		Provider:    d.providerType,
		Path:        "display",
		Items:       items,
		Location:    &rootLoc,
		DirectoryID: &dirID,
		Breadcrumbs: []storage.DirectoryBreadcrumb{{Name: "Root", Location: rootLoc}},
	}, nil
}

func (d *stableDriver) ListDirectory(ctx context.Context, loc storage.Location) (storage.DirectoryListing, error) {
	return d.ReadDirectory(ctx, loc, storage.DirectoryReadOptions{})
}

func (d *stableDriver) GetMetadata(ctx context.Context, fileID string) (storage.FileItem, error) {
	if err := ctx.Err(); err != nil {
		return storage.FileItem{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unreadableAfter && len(d.writes) > 0 {
		return storage.FileItem{}, &fault.Error{Code: fault.Provider, Message: "Metadata unavailable"}
	}
	item, ok := d.items[fileID]
	if !ok {
		return storage.FileItem{}, &fault.Error{Code: fault.NotFound, Message: "Item missing"}
	}
	if override, has := d.overrideConfirmed[fileID]; has {
		item.Name = override
	}
	return storage.CloneFileItem(item), nil
}

func (d *stableDriver) GetMetadataMany(ctx context.Context, fileIDs []string) ([]storage.FileItem, error) {
	out := make([]storage.FileItem, 0, len(fileIDs))
	for _, id := range fileIDs {
		item, err := d.GetMetadata(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

func (d *stableDriver) GetSingleMetadata(ctx context.Context, fileID string) (storage.RenameFile, error) {
	item, err := d.GetMetadata(ctx, fileID)
	if err != nil {
		return storage.RenameFile{}, err
	}
	return item.ToRenameFile(), nil
}

func (d *stableDriver) Rename(ctx context.Context, fileID, newName string) (storage.FileItem, error) {
	if err := ctx.Err(); err != nil {
		return storage.FileItem{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	item, ok := d.items[fileID]
	if !ok {
		return storage.FileItem{}, &fault.Error{Code: fault.NotFound, Message: "Item missing"}
	}
	item.Name = newName
	item.Path = "display/" + newName
	d.items[fileID] = item
	return storage.CloneFileItem(item), nil
}

func (d *stableDriver) RenameSingle(ctx context.Context, fileID, newName string) (storage.RenameFile, error) {
	item, err := d.RenameItem(ctx, storage.FileItem{ID: fileID}, newName)
	if err != nil {
		return storage.RenameFile{}, err
	}
	return item.ToRenameFile(), nil
}

func (d *stableDriver) RenameItem(ctx context.Context, source storage.FileItem, newName string) (storage.FileItem, error) {
	var item storage.FileItem
	err := scheduler.Attempt(ctx, nil, func(ctx context.Context) error {
		d.mu.Lock()
		d.writes = append(d.writes, storage.RenameRequest{FileID: source.ID, NewName: newName})
		lose := d.loseResponse
		d.loseResponse = false
		d.mu.Unlock()

		var err error
		item, err = d.Rename(ctx, source.ID, newName)
		if err == nil && lose {
			return &fault.Error{Code: fault.RenameOutcomeUnknown, Message: "Response lost after the write"}
		}
		return err
	})
	return item, err
}

func (d *stableDriver) ValidateName(name string) *storage.NameValidationIssue {
	if name == "" {
		return &storage.NameValidationIssue{Reason: "NAME_EMPTY", Message: "Empty name", Params: map[string]any{}}
	}
	return nil
}

func (d *stableDriver) ValidateTargetName(_ storage.FileItem, name string) *storage.NameValidationIssue {
	return d.ValidateName(name)
}

func (d *stableDriver) NormalizeName(name string) string { return name }
func (d *stableDriver) Close() error                     { return nil }

type gatedWriteDriver struct {
	*stableDriver
	started chan string
	release chan struct{}
}

func (d *gatedWriteDriver) RenameItem(ctx context.Context, source storage.FileItem, newName string) (storage.FileItem, error) {
	var item storage.FileItem
	err := scheduler.Attempt(ctx, nil, func(ctx context.Context) error {
		d.started <- source.ID
		if source.ID == "a" {
			<-d.release
		}
		var err error
		item, err = d.Rename(ctx, source.ID, newName)
		return err
	})
	return item, err
}

func (d *gatedWriteDriver) RenameSingle(ctx context.Context, id, newName string) (storage.RenameFile, error) {
	item, err := d.RenameItem(ctx, storage.FileItem{ID: id}, newName)
	return item.ToRenameFile(), err
}

type executeResult struct {
	resp ExecuteResponse
	err  error
}

type singleResult struct {
	resp SingleExecuteResponse
	err  error
}

func TestSingleAndBatchShareProviderBudgetAcrossConnections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writes := scheduler.New(map[string]scheduler.Limits{"stable": {MaxConcurrency: 1}})
		driver := &gatedWriteDriver{
			stableDriver: newStableDriver(map[string]string{"a": "A", "b": "B"}),
			started:      make(chan string, 2),
			release:      make(chan struct{}),
		}
		release := sync.OnceFunc(func() { close(driver.release) })
		defer release()
		env := newTestEnv(t, driver, testEnvOptions{
			storageID: "stable", canRename: true,
			writes: writes,
		})
		second, err := env.manager.Create(storage.CreateRequest{
			ProviderType: "stable", Name: "Second connection", Config: map[string]any{},
		})
		if err != nil {
			t.Fatal(err)
		}
		root := storage.RootLocation()
		snap, err := env.preview.Preview(t.Context(), PreviewRequest{
			StorageID: "stable", Location: &root, FileIDs: []string{"a"}, TargetName: new("AA"),
		})
		if err != nil || !snap.Valid {
			t.Fatalf("preview: %+v %v", snap, err)
		}

		batch := make(chan executeResult, 1)
		go func() {
			resp, err := env.execute.Execute(t.Context(), snap.PreviewID)
			batch <- executeResult{resp: resp, err: err}
		}()
		synctest.Wait()
		select {
		case id := <-driver.started:
			if id != "a" {
				t.Fatalf("first write = %s", id)
			}
		default:
			t.Fatal("batch write did not start")
		}

		single := make(chan singleResult, 1)
		go func() {
			resp, err := env.single.Execute(t.Context(), second.StorageID, SingleExecuteRequest{
				OperationID: "single", Revision: second.Revision, FileID: "b",
				OriginalName: "B", TargetName: "BB", Location: root,
			})
			single <- singleResult{resp: resp, err: err}
		}()
		synctest.Wait()
		if !env.manager.IsBusy(second.StorageID) || len(driver.started) != 0 {
			t.Fatal("second connection must hold its own execution while waiting for the shared write slot")
		}

		release()
		if got := <-batch; got.err != nil || got.resp.Counts.Renamed != 1 {
			t.Fatalf("batch: %+v", got)
		}
		if got := <-single; got.err != nil || got.resp.Counts.Renamed != 1 {
			t.Fatalf("single: %+v", got)
		}
		if id := <-driver.started; id != "b" {
			t.Fatalf("second write = %s", id)
		}
	})
}

func TestExecuteKeepsCommittedResultWhenDispatchExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		driver := &gatedWriteDriver{
			stableDriver: newStableDriver(map[string]string{"a": "A", "b": "B"}),
			started:      make(chan string, 2),
			release:      make(chan struct{}),
		}
		release := sync.OnceFunc(func() { close(driver.release) })
		defer release()
		timeout := time.Second
		env := newTestEnv(t, driver, testEnvOptions{
			storageID: "stable", canRename: true,
			engine:   mappingEngine(map[string]string{"A": "AA", "B": "BB"}),
			execOpts: ExecuteOptions{WriteTimeout: &timeout},
		})
		root := storage.RootLocation()
		preview, err := env.preview.Preview(t.Context(), PreviewRequest{
			StorageID: "stable", Location: &root, FileIDs: []string{"a", "b"},
		})
		if err != nil || !preview.Valid {
			t.Fatalf("preview: %+v %v", preview, err)
		}
		done := make(chan executeResult, 1)
		go func() {
			resp, err := env.execute.Execute(t.Context(), preview.PreviewID)
			done <- executeResult{resp: resp, err: err}
		}()
		if id := <-driver.started; id != "a" {
			t.Fatalf("first write = %s", id)
		}
		time.Sleep(timeout)
		synctest.Wait()
		if !env.manager.IsBusy("stable") {
			t.Fatal("the connection must stay occupied while the admitted write finishes")
		}
		release()
		got := <-done
		if got.err != nil || got.resp.Status != ExecutionIncomplete ||
			got.resp.Counts != (ResultCounts{Renamed: 1, Skipped: 1}) ||
			got.resp.Items[1].Details["stop_reason"] != writeDeadline || len(driver.started) != 0 {
			t.Fatalf("expected one completed write and one unattempted item: %+v", got)
		}
	})
}

func TestExecuteValidPreviewOnceAndSnapshotIsolation(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := newLocalEnv(t, root, nil)
	target := "saved.txt"
	req := PreviewRequest{
		StorageID:  "local",
		FileIDs:    []string{"one.txt"},
		TargetName: &target,
	}
	preview, err := env.preview.Preview(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	// Mutating request and returned preview response must not affect execution.
	target = "tampered.txt"
	req.FileIDs[0] = "tampered.txt"
	preview.Items[0].NewName = "response-tampered.txt"

	res, err := env.execute.Execute(t.Context(), preview.PreviewID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ExecutionCompleted || res.Counts != (ResultCounts{Renamed: 1}) ||
		len(res.Items) != 1 || res.Items[0].Status != StatusRenamed ||
		res.Items[0].FileID != "one.txt" || res.Items[0].NewName != "saved.txt" ||
		res.Items[0].ActualName == nil || *res.Items[0].ActualName != "saved.txt" ||
		res.Items[0].CurrentFile == nil || res.Items[0].CurrentFile.ID != "saved.txt" {
		t.Fatalf("unexpected execute result: %+v", res)
	}
	data, err := os.ReadFile(filepath.Join(root, "saved.txt"))
	if err != nil || string(data) != "source" {
		t.Fatalf("renamed file missing or altered: %q %v", string(data), err)
	}

	// Second execution of consumed preview returns PREVIEW_NOT_FOUND.
	_, err = env.execute.Execute(t.Context(), preview.PreviewID)
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.PreviewNotFound {
		t.Fatalf("expected PREVIEW_NOT_FOUND on replay, got %v", err)
	}
}

func TestExecuteRevalidationRejectionsAndExecutionStartedFalse(t *testing.T) {
	t.Run("source-changed", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("one"), 0o644); err != nil {
			t.Fatal(err)
		}
		env := newLocalEnv(t, root, mappingEngine(map[string]string{"one.txt": "new.txt"}))
		preview, err := env.preview.Preview(t.Context(), PreviewRequest{
			StorageID: "local",
			FileIDs:   []string{"one.txt"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(root, "one.txt"), filepath.Join(root, "external.txt")); err != nil {
			t.Fatal(err)
		}
		_, err = env.execute.Execute(t.Context(), preview.PreviewID)
		if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.PreviewExpired || fe.Details["execution_started"] != false {
			t.Fatalf("expected PREVIEW_EXPIRED with execution_started=false, got %v", err)
		}
	})

	t.Run("invalid-preview", func(t *testing.T) {
		root := t.TempDir()
		for _, f := range []string{"one.txt", "occupied.txt"} {
			if err := os.WriteFile(filepath.Join(root, f), []byte(f), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		env := newLocalEnv(t, root, mappingEngine(map[string]string{"one.txt": "occupied.txt"}))
		preview, err := env.preview.Preview(t.Context(), PreviewRequest{
			StorageID: "local",
			FileIDs:   []string{"one.txt"},
		})
		if err != nil || preview.Valid {
			t.Fatalf("expected invalid preview: %+v %v", preview, err)
		}
		_, err = env.execute.Execute(t.Context(), preview.PreviewID)
		if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.Validation || fe.Details["execution_started"] != false {
			t.Fatalf("expected VALIDATION_ERROR with execution_started=false, got %v", err)
		}
		prog, err := env.execute.Progress(preview.PreviewID)
		if err != nil || prog.Phase != PhaseFailed || prog.Processed != 0 || prog.Error == nil {
			t.Fatalf("unexpected failed progress: %+v %v", prog, err)
		}
	})

	t.Run("new-conflict-after-preview", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("one"), 0o644); err != nil {
			t.Fatal(err)
		}
		env := newLocalEnv(t, root, mappingEngine(map[string]string{"one.txt": "target.txt"}))
		preview, err := env.preview.Preview(t.Context(), PreviewRequest{
			StorageID: "local",
			FileIDs:   []string{"one.txt"},
		})
		if err != nil || !preview.Valid {
			t.Fatalf("expected valid preview: %+v %v", preview, err)
		}
		if err := os.WriteFile(filepath.Join(root, "target.txt"), []byte("external"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err = env.execute.Execute(t.Context(), preview.PreviewID)
		if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.PreviewExpired || fe.Details["execution_started"] != false {
			t.Fatalf("expected PREVIEW_EXPIRED on new conflict, got %v", err)
		}
	})
}

func TestExecuteDirectoryRenameDoesNotRenameChildren(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "season-one")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "episode-one.txt"), []byte("ep"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := newLocalEnv(t, root, mappingEngine(map[string]string{"season-one": "season-01"}))
	preview, err := env.preview.Preview(t.Context(), PreviewRequest{
		StorageID: "local",
		FileIDs:   []string{"season-one"},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := env.execute.Execute(t.Context(), preview.PreviewID)
	if err != nil || res.Status != ExecutionCompleted {
		t.Fatalf("unexpected execute result: %+v %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(root, "season-01", "episode-one.txt")); err != nil {
		t.Fatalf("child file should stay intact under renamed directory: %v", err)
	}
}

func TestUnknownReconciledWithDifferentActualNameReportsFailed(t *testing.T) {
	drv := newStableDriver(map[string]string{"1": "A", "2": "B"})
	drv.loseResponse = true
	drv.overrideConfirmed["1"] = "external-name"
	env := newTestEnv(t, drv, testEnvOptions{
		storageID: "stable",
		canRename: true,
		engine:    mappingEngine(map[string]string{"A": "X", "B": "Y"}),
	})
	rootLoc := storage.RootLocation()
	preview, err := env.preview.Preview(t.Context(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   []string{"1", "2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := env.execute.Execute(t.Context(), preview.PreviewID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ExecutionIncomplete || res.Counts != (ResultCounts{Renamed: 1, Failed: 1}) {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Items[0].Status != StatusFailed || res.Items[0].ErrorCode == nil || *res.Items[0].ErrorCode != fault.Provider ||
		res.Items[0].ActualName == nil || *res.Items[0].ActualName != "external-name" {
		t.Fatalf("expected verified different name failure: %+v", res.Items[0])
	}
	if res.Items[1].Status != StatusRenamed || res.Items[1].ActualName == nil || *res.Items[1].ActualName != "Y" {
		t.Fatalf("expected item 2 reconciled as renamed: %+v", res.Items[1])
	}
}

func TestExecuteCachePatchAndInvalidationIntegration(t *testing.T) {
	drv := newStableDriver(map[string]string{"1": "alpha.txt", "2": "beta.txt"})
	env := newTestEnv(t, drv, testEnvOptions{
		storageID:        "stable",
		canRename:        true,
		cacheDirectories: true,
		engine:           mappingEngine(map[string]string{"alpha.txt": "alpha-new.txt"}),
	})

	// Prime the directory cache.
	rootLoc := storage.RootLocation()
	if _, err := env.directories.ListDirectory(t.Context(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached}); err != nil {
		t.Fatal(err)
	}
	if drv.listCalls != 1 {
		t.Fatalf("expected 1 list call, got %d", drv.listCalls)
	}

	// Preview reuses cached directory listing (still 1 list call).
	preview, err := env.preview.Preview(t.Context(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   []string{"1"},
	})
	if err != nil || !preview.Valid {
		t.Fatalf("preview failed: %+v %v", preview, err)
	}
	if drv.listCalls != 1 {
		t.Fatalf("preview should reuse directory cache, got %d list calls", drv.listCalls)
	}

	// Execute does 1 verify read, renames file 1, and patches cache in-place.
	res, err := env.execute.Execute(t.Context(), preview.PreviewID)
	if err != nil || res.Status != ExecutionCompleted {
		t.Fatalf("execute failed: %+v %v", res, err)
	}
	if drv.verifyCalls != 1 {
		t.Fatalf("expected 1 verify read, got %d", drv.verifyCalls)
	}

	// Cached read after execute hits the patched cache without calling driver!
	callsBefore := drv.listCalls
	listing, err := env.directories.ListDirectory(t.Context(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached})
	if err != nil {
		t.Fatal(err)
	}
	if drv.listCalls != callsBefore {
		t.Fatalf("expected cached listing hit after patched rename, got %d -> %d calls", callsBefore, drv.listCalls)
	}
	if listing.Items[0].Name != "alpha-new.txt" {
		t.Fatalf("cached listing was not patched: %+v", listing.Items)
	}

	// Now inject an unresolved unknown write -> cache MUST be invalidated!
	env2 := newTestEnv(t, drv, testEnvOptions{
		storageID:        "stable",
		canRename:        true,
		cacheDirectories: true,
		engine:           mappingEngine(map[string]string{"beta.txt": "beta-new.txt"}),
	})
	if _, err := env2.directories.ListDirectory(t.Context(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached}); err != nil {
		t.Fatal(err)
	}
	p2, err := env2.preview.Preview(t.Context(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   []string{"2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	drv.loseResponse = true
	drv.unreadableAfter = true
	res2, err := env2.execute.Execute(t.Context(), p2.PreviewID)
	if err != nil || res2.Status != ExecutionIncomplete || res2.Items[0].Status != StatusUnknown {
		t.Fatalf("expected unknown execute result: %+v %v", res2, err)
	}
	// Cache must be empty after unknown write so next cached read hits driver.
	callsBefore = drv.listCalls
	if _, err := env2.directories.ListDirectory(t.Context(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached}); err != nil {
		t.Fatal(err)
	}
	if drv.listCalls != callsBefore+1 {
		t.Fatalf("expected cache miss after unknown write invalidation, listCalls=%d -> %d", callsBefore, drv.listCalls)
	}
}

func TestExecuteConsecutiveBatchRenamesWithPatchedCache(t *testing.T) {
	drv := newStableDriver(map[string]string{
		"1": "alpha.txt",
		"2": "beta.txt",
	})
	for id, item := range drv.items {
		item.RenameResource = storage.RenameResource{Drive: "drive-1", ID: id}
		item.RenameParent = storage.RenameResource{Drive: "drive-1", ID: drv.dirID}
		drv.items[id] = item
	}

	env := newTestEnv(t, drv, testEnvOptions{
		storageID:        "stable",
		canRename:        true,
		cacheDirectories: true,
		engine: mappingEngine(map[string]string{
			"alpha.txt":    "alpha-v1.txt",
			"beta.txt":     "beta-v1.txt",
			"alpha-v1.txt": "alpha-v2.txt",
			"beta-v1.txt":  "beta-v2.txt",
		}),
	})

	rootLoc := storage.RootLocation()
	if _, err := env.directories.ListDirectory(t.Context(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached}); err != nil {
		t.Fatal(err)
	}

	// First batch rename: preview hits cache, execute verifies live and patches cache in-place.
	preview1, err := env.preview.Preview(t.Context(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   []string{"1", "2"},
	})
	if err != nil || !preview1.Valid {
		t.Fatalf("first preview failed: %+v %v", preview1, err)
	}
	res1, err := env.execute.Execute(t.Context(), preview1.PreviewID)
	if err != nil || res1.Status != ExecutionCompleted || res1.Counts != (ResultCounts{Renamed: 2}) {
		t.Fatalf("first execute failed: %+v %v", res1, err)
	}

	// Second batch rename on the exact same files: preview hits patched cache without calling driver,
	// and execute revalidation must succeed instead of failing with PREVIEW_EXPIRED.
	listCallsBefore := drv.listCalls
	preview2, err := env.preview.Preview(t.Context(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   []string{"1", "2"},
	})
	if err != nil || !preview2.Valid {
		t.Fatalf("second preview failed: %+v %v", preview2, err)
	}
	if drv.listCalls != listCallsBefore {
		t.Fatalf("second preview should reuse patched directory cache, got %d -> %d list calls", listCallsBefore, drv.listCalls)
	}
	res2, err := env.execute.Execute(t.Context(), preview2.PreviewID)
	if err != nil || res2.Status != ExecutionCompleted || res2.Counts != (ResultCounts{Renamed: 2}) {
		t.Fatalf("second execute failed: %+v %v", res2, err)
	}

	// Verify cached listing reflects second batch names and preserves RenameResource/RenameParent.
	listCallsAfter := drv.listCalls
	cached, err := env.directories.ListDirectory(t.Context(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached})
	if err != nil {
		t.Fatal(err)
	}
	if drv.listCalls != listCallsAfter {
		t.Fatalf("expected cache hit after second batch rename, got %d -> %d list calls", listCallsAfter, drv.listCalls)
	}
	if len(cached.Items) != 2 || cached.Items[0].Name != "alpha-v2.txt" || cached.Items[1].Name != "beta-v2.txt" {
		t.Fatalf("unexpected final cached names: %+v", cached.Items)
	}
	for _, item := range cached.Items {
		if item.RenameResource != (storage.RenameResource{Drive: "drive-1", ID: item.ID}) ||
			item.RenameParent != (storage.RenameResource{Drive: "drive-1", ID: drv.dirID}) {
			t.Fatalf("expected preserved rename identity after consecutive patches, got %+v", item)
		}
	}
}
