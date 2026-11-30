package rename

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type directDriver struct {
	mu             sync.Mutex
	renameErr      error
	confirmedName  *string
	directName     *string
	writes         int
	reads          int
	started        chan struct{}
	release        chan struct{}
	noDisplayPaths bool
}

func (d *directDriver) ProviderType() string { return "custom-direct" }
func (d *directDriver) ReadDirectory(context.Context, storage.Location, storage.DirectoryReadOptions) (storage.DirectoryListing, error) {
	return storage.DirectoryListing{}, errors.New("single rename must not list directory")
}
func (d *directDriver) ListDirectory(context.Context, storage.Location) (storage.DirectoryListing, error) {
	return storage.DirectoryListing{}, errors.New("single rename must not list directory")
}
func (d *directDriver) GetMetadata(context.Context, string) (storage.FileItem, error) {
	return storage.FileItem{}, errors.New("not used by single rename")
}
func (d *directDriver) GetMetadataMany(context.Context, []string) ([]storage.FileItem, error) {
	return nil, errors.New("not used by single rename")
}
func (d *directDriver) renameFile(name string) storage.RenameFile {
	loc := storage.IDLocation("opaque-id")
	parentLoc := storage.RootLocation()
	rf := storage.RenameFile{
		ID:             "opaque-id",
		Name:           name,
		IsDirectory:    false,
		Location:       &loc,
		ParentLocation: &parentLoc,
	}
	if !d.noDisplayPaths {
		p := name
		pp := ""
		rf.Path = &p
		rf.ParentPath = &pp
	}
	return rf
}
func (d *directDriver) GetSingleMetadata(ctx context.Context, fileID string) (storage.RenameFile, error) {
	d.mu.Lock()
	d.reads++
	confirmed := d.confirmedName
	d.mu.Unlock()
	if confirmed == nil {
		return storage.RenameFile{}, &fault.Error{Code: fault.NotFound, Message: "Cannot confirm the write"}
	}
	return d.renameFile(*confirmed), nil
}
func (d *directDriver) Rename(context.Context, string, string) (storage.FileItem, error) {
	return storage.FileItem{}, errors.New("not used by single rename")
}
func (d *directDriver) RenameSingle(ctx context.Context, fileID, newName string) (storage.RenameFile, error) {
	var result storage.RenameFile
	err := scheduler.Attempt(ctx, nil, func(context.Context) error {
		var err error
		result, err = d.rename(fileID, newName)
		return err
	})
	return result, err
}

func (d *directDriver) rename(fileID, newName string) (storage.RenameFile, error) {
	if fileID != "opaque-id" {
		return storage.RenameFile{}, errors.New("unexpected file_id")
	}
	d.mu.Lock()
	d.writes++
	started := d.started
	release := d.release
	err := d.renameErr
	directName := d.directName
	d.mu.Unlock()

	if started != nil {
		close(started)
	}
	if release != nil {
		<-release
	}
	if err != nil {
		return storage.RenameFile{}, err
	}
	if directName != nil {
		return d.renameFile(*directName), nil
	}
	return d.renameFile(newName), nil
}
func (d *directDriver) RenameItem(context.Context, storage.FileItem, string) (storage.FileItem, error) {
	return storage.FileItem{}, errors.New("not used by single rename")
}
func (d *directDriver) ValidateName(string) *storage.NameValidationIssue { return nil }
func (d *directDriver) ValidateTargetName(storage.FileItem, string) *storage.NameValidationIssue {
	return nil
}
func (d *directDriver) NormalizeName(name string) string { return name }
func (d *directDriver) Close() error                     { return nil }

func singleReq() SingleExecuteRequest {
	return SingleExecuteRequest{
		OperationID:  "72ec54b8-8818-42ec-9ca1-7ae217976c53",
		Revision:     1,
		FileID:       "opaque-id",
		OriginalName: "displayed-before-external-change.txt",
		TargetName:   "new.txt",
		Location:     storage.RootLocation(),
	}
}

func TestSingleUnknownWriteReconciledOnceWithoutReplay(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	cases := []struct {
		name          string
		confirmedName *string
		wantStatus    ItemStatus
		wantExec      ExecutionStatus
		wantCode      *fault.Code
		wantActual    *string
	}{
		{
			name:          "confirmed-target",
			confirmedName: strPtr("new.txt"),
			wantStatus:    StatusRenamed,
			wantExec:      ExecutionCompleted,
			wantActual:    strPtr("new.txt"),
		},
		{
			name:          "confirmed-different-name",
			confirmedName: strPtr("external.txt"),
			wantStatus:    StatusFailed,
			wantExec:      ExecutionIncomplete,
			wantCode:      func() *fault.Code { c := fault.Provider; return &c }(),
			wantActual:    strPtr("external.txt"),
		},
		{
			name:          "unconfirmed-unknown",
			confirmedName: nil,
			wantStatus:    StatusUnknown,
			wantExec:      ExecutionIncomplete,
			wantCode:      func() *fault.Code { c := fault.RenameOutcomeUnknown; return &c }(),
			wantActual:    nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			drv := &directDriver{
				renameErr:     &fault.Error{Code: fault.RenameOutcomeUnknown, Message: "Lost response"},
				confirmedName: tc.confirmedName,
			}
			env := newTestEnv(t, drv, testEnvOptions{storageID: "direct", canRename: true})
			res, err := env.single.Execute(context.Background(), "direct", singleReq())
			if err != nil {
				t.Fatal(err)
			}
			if drv.writes != 1 || drv.reads != 1 {
				t.Fatalf("expected 1 write and 1 verification read, got writes=%d reads=%d", drv.writes, drv.reads)
			}
			if res.Status != tc.wantExec || len(res.Items) != 1 {
				t.Fatalf("unexpected response: %+v", res)
			}
			item := res.Items[0]
			if item.Status != tc.wantStatus {
				t.Fatalf("got status %s, want %s", item.Status, tc.wantStatus)
			}
			if !storage.EqualPtr(item.ErrorCode, tc.wantCode) {
				t.Fatalf("got error_code %v, want %v", item.ErrorCode, tc.wantCode)
			}
			if !storage.EqualPtr(item.ActualName, tc.wantActual) {
				t.Fatalf("got actual_name %v, want %v", item.ActualName, tc.wantActual)
			}
			if tc.wantStatus == StatusRenamed && (item.CurrentFile == nil || item.CurrentFile.Name != "new.txt") {
				t.Fatalf("expected confirmed current_file: %+v", item)
			}
		})
	}
}

func TestSingleDirectResponseRequiresConfirmedTargetName(t *testing.T) {
	other := "unexpected.txt"
	drv := &directDriver{directName: &other}
	env := newTestEnv(t, drv, testEnvOptions{storageID: "direct", canRename: true})

	res, err := env.single.Execute(context.Background(), "direct", singleReq())
	if err != nil {
		t.Fatal(err)
	}
	item := res.Items[0]
	if res.Status != ExecutionIncomplete || item.Status != StatusFailed ||
		item.ErrorCode == nil || *item.ErrorCode != fault.Provider ||
		item.ActualName == nil || *item.ActualName != "unexpected.txt" {
		t.Fatalf("direct single rename mismatch should report verified failure: %+v", res)
	}
}

func TestSingleRenameAllowsNilDisplayPaths(t *testing.T) {
	drv := &directDriver{noDisplayPaths: true}
	env := newTestEnv(t, drv, testEnvOptions{storageID: "direct", canRename: true})

	res, err := env.single.Execute(context.Background(), "direct", singleReq())
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ExecutionCompleted || res.Items[0].CurrentFile == nil ||
		res.Items[0].CurrentFile.Path != nil || res.Items[0].CurrentFile.ParentPath != nil {
		t.Fatalf("expected nil display paths on RenameFile: %+v", res)
	}
}

func TestSingleRenameRejectsStaleRevisionBusyAndUnsupportedBeforeWriting(t *testing.T) {
	drv := &directDriver{}
	env := newTestEnv(t, drv, testEnvOptions{storageID: "direct", canRename: true})

	stale := singleReq()
	stale.Revision = 2
	_, err := env.single.Execute(context.Background(), "direct", stale)
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
		t.Fatalf("expected STORAGE_CONNECTION_CHANGED, got %v", err)
	}

	guard, err := env.manager.AcquireExecution("direct", 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = env.single.Execute(context.Background(), "direct", singleReq())
	guard.Release()
	if !errors.As(err, &fe) || fe.Code != fault.StorageBusy {
		t.Fatalf("expected STORAGE_BUSY, got %v", err)
	}

	roEnv := newTestEnv(t, drv, testEnvOptions{storageID: "direct", canRename: false})
	_, err = roEnv.single.Execute(context.Background(), "direct", singleReq())
	if !errors.As(err, &fe) || fe.Code != fault.Validation {
		t.Fatalf("expected VALIDATION_ERROR for non-renamable storage, got %v", err)
	}
	if drv.writes != 0 {
		t.Fatalf("driver must not write when rejected upfront, got %d writes", drv.writes)
	}
}

func TestCancelledSingleWriteContinuesAndReleasesConnection(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	drv := &directDriver{started: started, release: release}
	env := newTestEnv(t, drv, testEnvOptions{storageID: "direct", canRename: true})

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := env.single.Execute(ctx, "direct", singleReq())
		errCh <- err
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for single rename start")
	}

	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("caller did not return promptly after cancellation")
	}

	// Another single rename must be rejected with STORAGE_BUSY while write finishes.
	_, busyErr := env.single.Execute(context.Background(), "direct", singleReq())
	var fe *fault.Error
	if !errors.As(busyErr, &fe) || fe.Code != fault.StorageBusy {
		t.Fatalf("expected STORAGE_BUSY while detached write runs, got %v", busyErr)
	}

	close(release)
	if err := env.single.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Guard must now be released.
	guard, err := env.manager.AcquireExecution("direct", 1)
	if err != nil {
		t.Fatalf("connection should be free after completion: %v", err)
	}
	guard.Release()
	if drv.writes != 1 {
		t.Fatalf("expected exactly 1 write, got %d", drv.writes)
	}
}

type blockingCachedSingleDriver struct {
	*stableDriver
	started chan struct{}
	release chan struct{}
}

func (d *blockingCachedSingleDriver) RenameSingle(ctx context.Context, fileID, newName string) (storage.RenameFile, error) {
	close(d.started)
	<-d.release
	return d.stableDriver.RenameSingle(ctx, fileID, newName)
}

func TestCancelledSingleWritePatchesDirectoryCache(t *testing.T) {
	base := newStableDriver(map[string]string{"1": "alpha.txt"})
	drv := &blockingCachedSingleDriver{
		stableDriver: base,
		started:      make(chan struct{}),
		release:      make(chan struct{}),
	}
	env := newTestEnv(t, drv, testEnvOptions{
		storageID:        "stable",
		canRename:        true,
		cacheDirectories: true,
	})

	rootLoc := storage.RootLocation()
	if _, err := env.directories.ListDirectory(context.Background(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := env.single.Execute(ctx, "stable", SingleExecuteRequest{
			OperationID:  "72ec54b8-8818-42ec-9ca1-7ae217976c53",
			Revision:     1,
			FileID:       "1",
			OriginalName: "alpha.txt",
			TargetName:   "alpha-bg.txt",
			Location:     rootLoc,
		})
		errCh <- err
	}()

	<-drv.started
	cancel()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	close(drv.release)
	if err := env.single.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}

	callsBefore := drv.listCalls
	listing, err := env.directories.ListDirectory(context.Background(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached})
	if err != nil || drv.listCalls != callsBefore {
		t.Fatalf("expected patched cache hit after cancelled single write: calls=%d->%d err=%v", callsBefore, drv.listCalls, err)
	}
	if listing.Items[0].Name != "alpha-bg.txt" {
		t.Fatalf("expected patched name alpha-bg.txt, got %+v", listing.Items)
	}
}

func TestSingleAndBatchMutualExclusionAndCachePatching(t *testing.T) {
	drv := newStableDriver(map[string]string{"1": "alpha.txt", "2": "beta.txt"})
	env := newTestEnv(t, drv, testEnvOptions{
		storageID:        "stable",
		canRename:        true,
		cacheDirectories: true,
		engine:           mappingEngine(map[string]string{"2": "beta-batch.txt", "beta.txt": "beta-batch.txt"}),
	})

	// Prime cache and create a preview for item 2.
	rootLoc := storage.RootLocation()
	if _, err := env.directories.ListDirectory(context.Background(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached}); err != nil {
		t.Fatal(err)
	}
	preview, err := env.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   []string{"2"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Single rename of item 1 patches cached parent directory and does NOT consume item 2's preview.
	singleRes, err := env.single.Execute(context.Background(), "stable", SingleExecuteRequest{
		OperationID:  "72ec54b8-8818-42ec-9ca1-7ae217976c53",
		Revision:     1,
		FileID:       "1",
		OriginalName: "alpha.txt",
		TargetName:   "alpha-single.txt",
		Location:     rootLoc,
	})
	if err != nil || singleRes.Status != ExecutionCompleted {
		t.Fatalf("single rename failed: %+v %v", singleRes, err)
	}

	// Cached listing reflects single rename without extra driver call.
	callsBefore := drv.listCalls
	listing, err := env.directories.ListDirectory(context.Background(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached})
	if err != nil || drv.listCalls != callsBefore {
		t.Fatalf("expected patched cache hit after single rename: calls=%d->%d err=%v", callsBefore, drv.listCalls, err)
	}
	if listing.Items[0].Name != "alpha-single.txt" {
		t.Fatalf("expected patched name alpha-single.txt, got %+v", listing.Items)
	}

	// Preview for item 2 is still unconsumed and executable.
	if _, err := env.store.Get(preview.PreviewID); err != nil {
		t.Fatalf("single rename must not consume existing preview: %v", err)
	}

	// Mutual exclusion: holding ExecutionGuard blocks batch execute with STORAGE_BUSY.
	guard, err := env.manager.AcquireExecution("stable", 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = env.execute.Execute(context.Background(), preview.PreviewID)
	guard.Release()
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.StorageBusy {
		t.Fatalf("expected STORAGE_BUSY while connection is occupied, got %v", err)
	}
}
