package rename

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

// stableDriver simulates a cloud-like provider with opaque IDs, exact case
// comparison, configurable batch/concurrency limits, and fault injection.
type stableDriver struct {
	mu                sync.Mutex
	providerType      string
	batchSize         int
	concurrency       int
	items             map[string]storage.FileItem
	order             []string
	writes            [][]storage.RenameRequest
	loseResponse      bool
	unreadableAfter   bool
	overrideConfirmed map[string]string
	failTargets       map[string]bool
	dirID             string
	listCalls         int
	verifyCalls       int
}

func newStableDriver(names map[string]string) *stableDriver {
	d := &stableDriver{
		providerType:      "stable",
		batchSize:         2,
		concurrency:       1,
		items:             make(map[string]storage.FileItem, len(names)),
		overrideConfirmed: make(map[string]string),
		failTargets:       make(map[string]bool),
		dirID:             "directory",
	}
	keys := make([]string, 0, len(names))
	for k := range names {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	d.order = keys
	for _, id := range keys {
		name := names[id]
		loc := storage.IDLocation(id)
		parentLoc := storage.RootLocation()
		d.items[id] = storage.FileItem{
			ID:             id,
			Name:           name,
			Path:           "display/" + name,
			ParentPath:     "display",
			IsDirectory:    false,
			Location:       &loc,
			ParentLocation: &parentLoc,
		}
	}
	return d
}

func (d *stableDriver) setCanRename(id string, v *bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	item := d.items[id]
	item.CanRename = v
	d.items[id] = item
}

func (d *stableDriver) itemName(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.items[id].Name
}

func (d *stableDriver) ProviderType() string { return d.providerType }

func (d *stableDriver) ExecutionLimits() storage.ExecutionLimits {
	d.mu.Lock()
	defer d.mu.Unlock()
	return storage.ExecutionLimits{BatchSize: d.batchSize, Concurrency: d.concurrency}
}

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
	if d.failTargets[newName] {
		return storage.FileItem{}, &fault.Error{Code: fault.Provider, Message: "Write rejected"}
	}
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
	item, err := d.Rename(ctx, fileID, newName)
	if err != nil {
		return storage.RenameFile{}, err
	}
	return item.ToRenameFile(), nil
}

func (d *stableDriver) RenameMany(ctx context.Context, reqs []storage.RenameRequest) map[string]storage.RenameOutcome {
	d.mu.Lock()
	d.writes = append(d.writes, slices.Clone(reqs))
	lose := d.loseResponse
	if lose {
		d.loseResponse = false
	}
	d.mu.Unlock()

	outcomes := make(map[string]storage.RenameOutcome, len(reqs))
	for _, req := range reqs {
		item, err := d.Rename(ctx, req.FileID, req.NewName)
		if err != nil {
			outcomes[req.FileID] = storage.RenameOutcome{Err: err}
			continue
		}
		itemCopy := item
		outcomes[req.FileID] = storage.RenameOutcome{File: &itemCopy}
	}
	if lose {
		for _, req := range reqs {
			outcomes[req.FileID] = storage.RenameOutcome{
				Err: &fault.Error{
					Code:    fault.RenameOutcomeUnknown,
					Message: "Response lost after the write",
				},
			}
		}
	}
	return outcomes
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

// controlledBatchDriver uses deterministic logical group indices and per-group
// gates to observe concurrent group dispatch, reconciling pauses, and draining
// without depending on goroutine arrival order.
type controlledBatchDriver struct {
	*stableDriver
	ctlMu           sync.Mutex
	groups          map[int][]storage.RenameRequest
	gates           map[int]chan struct{}
	startedCh       chan int
	finishedCh      chan int
	active          int
	maxActive       int
	releaseAll      bool
	unknownGroup    int // -1 means none
	crashGroup      int // -1 means none
	panicGroup      int // -1 means none
	unknownIDs      map[string]bool
	metadataStarted chan struct{}
	metaStartOnce   sync.Once
	metadataRelease chan struct{}
	metaRelOnce     sync.Once
	orderedIDs      []string
}

func newControlledBatchDriver(count int) *controlledBatchDriver {
	names := make(map[string]string, count)
	ordered := make([]string, count)
	for i := 0; i < count; i++ {
		id := strconv.Itoa(i)
		ordered[i] = id
		names[id] = fmt.Sprintf("old-%d", i)
	}
	base := newStableDriver(names)
	base.order = ordered
	base.batchSize = 20
	base.concurrency = 2
	return &controlledBatchDriver{
		stableDriver:    base,
		groups:          make(map[int][]storage.RenameRequest),
		gates:           make(map[int]chan struct{}),
		startedCh:       make(chan int, 128),
		finishedCh:      make(chan int, 128),
		unknownGroup:    -1,
		crashGroup:      -1,
		panicGroup:      -1,
		unknownIDs:      make(map[string]bool),
		metadataStarted: make(chan struct{}),
		metadataRelease: make(chan struct{}),
		orderedIDs:      ordered,
	}
}

func (d *controlledBatchDriver) logicalGroupIndex(firstID string) int {
	pos, _ := strconv.Atoi(firstID)
	effBatch := d.batchSize
	n := len(d.orderedIDs)
	if d.concurrency >= 2 && effBatch < n && n <= 2*effBatch {
		effBatch = (n + 1) / 2
	}
	return pos / effBatch
}

func (d *controlledBatchDriver) gateLocked(idx int) chan struct{} {
	gate, ok := d.gates[idx]
	if !ok {
		gate = make(chan struct{})
		if d.releaseAll {
			close(gate)
		}
		d.gates[idx] = gate
	}
	return gate
}

func (d *controlledBatchDriver) releaseGroup(idx int) {
	d.ctlMu.Lock()
	gate := d.gateLocked(idx)
	d.ctlMu.Unlock()
	select {
	case <-gate:
	default:
		close(gate)
	}
}

func (d *controlledBatchDriver) releaseMetadata() {
	d.metaRelOnce.Do(func() { close(d.metadataRelease) })
}

func (d *controlledBatchDriver) releaseEverything() {
	d.ctlMu.Lock()
	d.releaseAll = true
	gates := make([]chan struct{}, 0, len(d.gates))
	for _, g := range d.gates {
		gates = append(gates, g)
	}
	d.ctlMu.Unlock()
	d.releaseMetadata()
	for _, g := range gates {
		select {
		case <-g:
		default:
			close(g)
		}
	}
}

func (d *controlledBatchDriver) groupCount() int {
	d.ctlMu.Lock()
	defer d.ctlMu.Unlock()
	return len(d.groups)
}

func (d *controlledBatchDriver) orderedGroups() [][]storage.RenameRequest {
	d.ctlMu.Lock()
	defer d.ctlMu.Unlock()
	keys := make([]int, 0, len(d.groups))
	for k := range d.groups {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([][]storage.RenameRequest, len(keys))
	for i, k := range keys {
		out[i] = d.groups[k]
	}
	return out
}

func (d *controlledBatchDriver) activeCount() (int, int) {
	d.ctlMu.Lock()
	defer d.ctlMu.Unlock()
	return d.active, d.maxActive
}

func (d *controlledBatchDriver) RenameMany(ctx context.Context, reqs []storage.RenameRequest) map[string]storage.RenameOutcome {
	d.ctlMu.Lock()
	idx := d.logicalGroupIndex(reqs[0].FileID)
	d.groups[idx] = slices.Clone(reqs)
	gate := d.gateLocked(idx)
	d.active++
	if d.active > d.maxActive {
		d.maxActive = d.active
	}
	crashIdx := d.crashGroup
	panicIdx := d.panicGroup
	unknownIdx := d.unknownGroup
	d.ctlMu.Unlock()

	d.startedCh <- idx
	defer func() {
		d.ctlMu.Lock()
		d.active--
		d.ctlMu.Unlock()
		d.finishedCh <- idx
	}()

	<-gate

	if idx == panicIdx {
		panic("injected driver panic")
	}
	if idx == crashIdx {
		outcomes := make(map[string]storage.RenameOutcome, len(reqs))
		for _, r := range reqs {
			outcomes[r.FileID] = storage.RenameOutcome{Err: errors.New("unexpected write failure")}
		}
		return outcomes
	}

	outcomes := d.stableDriver.RenameMany(ctx, reqs)
	if idx == unknownIdx {
		d.ctlMu.Lock()
		for _, r := range reqs {
			d.unknownIDs[r.FileID] = true
		}
		d.ctlMu.Unlock()
		for _, r := range reqs {
			outcomes[r.FileID] = storage.RenameOutcome{
				Err: &fault.Error{
					Code:    fault.RenameOutcomeUnknown,
					Message: "Write response lost",
				},
			}
		}
	}
	return outcomes
}

func (d *controlledBatchDriver) GetMetadata(ctx context.Context, fileID string) (storage.FileItem, error) {
	d.ctlMu.Lock()
	isUnknown := d.unknownIDs[fileID]
	d.ctlMu.Unlock()
	if isUnknown {
		d.metaStartOnce.Do(func() { close(d.metadataStarted) })
		<-d.metadataRelease
	}
	return d.stableDriver.GetMetadata(ctx, fileID)
}

func waitNextInt(t *testing.T, ch <-chan int) int {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for group signal")
		return -1
	}
}

func waitProcessed(t *testing.T, svc *ExecuteService, previewID string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p, err := svc.Progress(previewID)
		if err == nil && p.Processed == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	p, err := svc.Progress(previewID)
	t.Fatalf("timed out waiting for processed=%d (got %+v, err=%v)", want, p, err)
}

func startControlled(t *testing.T, ctx context.Context, drv *controlledBatchDriver) (*testEnv, string, <-chan struct {
	resp ExecuteResponse
	err  error
}) {
	t.Helper()
	names := make(map[string]string, len(drv.orderedIDs))
	for _, id := range drv.orderedIDs {
		names[fmt.Sprintf("old-%s", id)] = fmt.Sprintf("new-%s", id)
	}
	env := newTestEnv(t, drv, testEnvOptions{
		storageID: "stable",
		canRename: true,
		engine:    mappingEngine(names),
	})
	rootLoc := storage.RootLocation()
	preview, err := env.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   drv.orderedIDs,
	})
	if err != nil {
		t.Fatal(err)
	}
	resCh := make(chan struct {
		resp ExecuteResponse
		err  error
	}, 1)
	go func() {
		resp, execErr := env.execute.Execute(ctx, preview.PreviewID)
		resCh <- struct {
			resp ExecuteResponse
			err  error
		}{resp, execErr}
	}()
	return env, preview.PreviewID, resCh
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
	preview, err := env.preview.Preview(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	// Mutating request and returned preview response must not affect execution.
	tampered := "tampered.txt"
	req.TargetName = &tampered
	preview.Items[0].NewName = "response-tampered.txt"

	res, err := env.execute.Execute(context.Background(), preview.PreviewID)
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
	_, err = env.execute.Execute(context.Background(), preview.PreviewID)
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.PreviewNotFound {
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
		preview, err := env.preview.Preview(context.Background(), PreviewRequest{
			StorageID: "local",
			FileIDs:   []string{"one.txt"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(root, "one.txt"), filepath.Join(root, "external.txt")); err != nil {
			t.Fatal(err)
		}
		_, err = env.execute.Execute(context.Background(), preview.PreviewID)
		var fe *fault.Error
		if !errors.As(err, &fe) || fe.Code != fault.PreviewExpired || fe.Details["execution_started"] != false {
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
		preview, err := env.preview.Preview(context.Background(), PreviewRequest{
			StorageID: "local",
			FileIDs:   []string{"one.txt"},
		})
		if err != nil || preview.Valid {
			t.Fatalf("expected invalid preview: %+v %v", preview, err)
		}
		_, err = env.execute.Execute(context.Background(), preview.PreviewID)
		var fe *fault.Error
		if !errors.As(err, &fe) || fe.Code != fault.Validation || fe.Details["execution_started"] != false {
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
		preview, err := env.preview.Preview(context.Background(), PreviewRequest{
			StorageID: "local",
			FileIDs:   []string{"one.txt"},
		})
		if err != nil || !preview.Valid {
			t.Fatalf("expected valid preview: %+v %v", preview, err)
		}
		if err := os.WriteFile(filepath.Join(root, "target.txt"), []byte("external"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err = env.execute.Execute(context.Background(), preview.PreviewID)
		var fe *fault.Error
		if !errors.As(err, &fe) || fe.Code != fault.PreviewExpired || fe.Details["execution_started"] != false {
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
	preview, err := env.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "local",
		FileIDs:   []string{"season-one"},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := env.execute.Execute(context.Background(), preview.PreviewID)
	if err != nil || res.Status != ExecutionCompleted {
		t.Fatalf("unexpected execute result: %+v %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(root, "season-01", "episode-one.txt")); err != nil {
		t.Fatalf("child file should stay intact under renamed directory: %v", err)
	}
}

func TestExecuteProgressTracksCompletedBatchesAndExpires(t *testing.T) {
	drv := newControlledBatchDriver(41)
	drv.batchSize = 20
	drv.concurrency = 1

	env, previewID, resCh := startControlled(t, context.Background(), drv)
	defer drv.releaseEverything()

	if g := waitNextInt(t, drv.startedCh); g != 0 {
		t.Fatalf("expected group 0 first, got %d", g)
	}
	drv.releaseGroup(0)
	if g := waitNextInt(t, drv.startedCh); g != 1 {
		t.Fatalf("expected group 1 second, got %d", g)
	}
	waitProcessed(t, env.execute, previewID, 20)

	prog, err := env.execute.Progress(previewID)
	if err != nil || prog.Total != 41 || prog.Processed != 20 || prog.Phase != PhaseRenaming {
		t.Fatalf("unexpected mid-batch progress: %+v %v", prog, err)
	}
	// Mutating returned progress copy must not affect stored progress.
	prog.Processed = 0
	prog2, err := env.execute.Progress(previewID)
	if err != nil || prog2.Processed != 20 {
		t.Fatalf("progress copy mutated internal state: %+v %v", prog2, err)
	}

	drv.releaseEverything()
	out := <-resCh
	if out.err != nil || out.resp.Status != ExecutionCompleted {
		t.Fatalf("unexpected result: %+v %v", out.resp, out.err)
	}
	finalProg, err := env.execute.Progress(previewID)
	if err != nil || finalProg.Phase != PhaseFinished || finalProg.Processed != 41 || finalProg.Total != 41 {
		t.Fatalf("unexpected final progress: %+v %v", finalProg, err)
	}

	// Progress survives preview release and expires after 10 minutes.
	env.store.Release(previewID, "stable")
	if _, err := env.execute.Progress(previewID); err != nil {
		t.Fatalf("progress should survive preview release: %v", err)
	}
	env.clock.Advance(10 * time.Minute)
	_, err = env.execute.Progress(previewID)
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.PreviewNotFound {
		t.Fatalf("expected PREVIEW_NOT_FOUND after progress TTL, got %v", err)
	}
}

func TestConcurrentGroupsRollForwardAndPreserveOrder(t *testing.T) {
	drv := newControlledBatchDriver(61)
	env, previewID, resCh := startControlled(t, context.Background(), drv)
	defer drv.releaseEverything()

	firstTwo := []int{waitNextInt(t, drv.startedCh), waitNextInt(t, drv.startedCh)}
	slices.Sort(firstTwo)
	if !slices.Equal(firstTwo, []int{0, 1}) {
		t.Fatalf("expected groups [0, 1], got %v", firstTwo)
	}
	active, maxActive := drv.activeCount()
	if active != 2 || maxActive != 2 {
		t.Fatalf("expected active=maxActive=2, got active=%d max=%d", active, maxActive)
	}

	// Release group 1 before group 0 -> group 2 starts while group 0 is still blocked.
	drv.releaseGroup(1)
	if g := waitNextInt(t, drv.startedCh); g != 2 {
		t.Fatalf("expected group 2 after group 1 finished, got %d", g)
	}
	waitProcessed(t, env.execute, previewID, 20)

	drv.releaseGroup(2)
	if g := waitNextInt(t, drv.startedCh); g != 3 {
		t.Fatalf("expected group 3, got %d", g)
	}
	waitProcessed(t, env.execute, previewID, 40)

	drv.releaseGroup(3)
	waitProcessed(t, env.execute, previewID, 41)

	// Group 0 still running so execution must not be done yet.
	select {
	case out := <-resCh:
		t.Fatalf("execution completed prematurely: %+v %v", out.resp, out.err)
	default:
	}

	drv.releaseGroup(0)
	out := <-resCh
	if out.err != nil || out.resp.Status != ExecutionCompleted {
		t.Fatalf("unexpected result: %+v %v", out.resp, out.err)
	}
	gotIDs := make([]string, len(out.resp.Items))
	for i, item := range out.resp.Items {
		gotIDs[i] = item.FileID
	}
	if !slices.Equal(gotIDs, drv.orderedIDs) {
		t.Fatal("response items did not preserve requested order")
	}
	groups := drv.orderedGroups()
	groupSizes := make([]int, len(groups))
	for i, g := range groups {
		groupSizes[i] = len(g)
	}
	if !slices.Equal(groupSizes, []int{20, 20, 20, 1}) {
		t.Fatalf("unexpected group sizes: %v", groupSizes)
	}
}

func TestConcurrentBatchSplittingBoundaries(t *testing.T) {
	cases := []struct {
		count      int
		wantGroups []int
	}{
		{7, []int{7}},
		{21, []int{11, 10}},
		{40, []int{20, 20}},
		{41, []int{20, 20, 1}},
		{1001, nil},
	}
	for _, tc := range cases {
		t.Run(strconv.Itoa(tc.count), func(t *testing.T) {
			drv := newControlledBatchDriver(tc.count)
			drv.releaseEverything()
			env, previewID, resCh := startControlled(t, context.Background(), drv)
			out := <-resCh
			if out.err != nil || out.resp.Status != ExecutionCompleted {
				t.Fatalf("count=%d: unexpected result %+v %v", tc.count, out.resp, out.err)
			}
			var submitted []string
			var sizes []int
			for _, g := range drv.orderedGroups() {
				if len(g) == 0 || len(g) > 20 {
					t.Fatalf("group size out of range: %d", len(g))
				}
				sizes = append(sizes, len(g))
				for _, r := range g {
					submitted = append(submitted, r.FileID)
				}
			}
			if !slices.Equal(submitted, drv.orderedIDs) {
				t.Fatalf("submitted IDs mismatch for count=%d", tc.count)
			}
			if tc.wantGroups != nil && !slices.Equal(sizes, tc.wantGroups) {
				t.Fatalf("count=%d: got groups %v, want %v", tc.count, sizes, tc.wantGroups)
			}
			if _, maxActive := drv.activeCount(); maxActive > 2 {
				t.Fatalf("maxActive exceeded concurrency limit: %d", maxActive)
			}
			prog, err := env.execute.Progress(previewID)
			if err != nil || prog.Processed != tc.count {
				t.Fatalf("unexpected final progress: %+v %v", prog, err)
			}
		})
	}
}

func TestUnknownGroupPausesRefillAndDrainsInFlight(t *testing.T) {
	for _, unreadable := range []bool{false, true} {
		name := "reconciled"
		if unreadable {
			name = "unresolved"
		}
		t.Run(name, func(t *testing.T) {
			drv := newControlledBatchDriver(60)
			drv.unknownGroup = 0
			drv.unreadableAfter = unreadable

			env, previewID, resCh := startControlled(t, context.Background(), drv)
			defer drv.releaseEverything()

			_ = waitNextInt(t, drv.startedCh)
			_ = waitNextInt(t, drv.startedCh)

			// Group 0 hits unknown and pauses inside GetMetadata.
			drv.releaseGroup(0)
			select {
			case <-drv.metadataStarted:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for metadata verification")
			}

			// Group 1 finishes while group 0 is reconciling; group 2 MUST NOT start yet.
			drv.releaseGroup(1)
			waitProcessed(t, env.execute, previewID, 20)
			time.Sleep(20 * time.Millisecond)
			if got := drv.groupCount(); got != 2 {
				t.Fatalf("refill must stay paused during unknown reconciliation, got %d groups", got)
			}

			drv.releaseMetadata()
			if !unreadable {
				if g := waitNextInt(t, drv.startedCh); g != 2 {
					t.Fatalf("expected group 2 to resume after reconciliation, got %d", g)
				}
				drv.releaseGroup(2)
			}
			out := <-resCh
			if out.err != nil {
				t.Fatal(out.err)
			}
			if unreadable {
				if drv.groupCount() != 2 || out.resp.Status != ExecutionIncomplete {
					t.Fatalf("expected stopped batch with 2 groups: groups=%d status=%s", drv.groupCount(), out.resp.Status)
				}
				if out.resp.Counts != (ResultCounts{Renamed: 20, Skipped: 20, Unknown: 20}) {
					t.Fatalf("unexpected counts: %+v", out.resp.Counts)
				}
				for _, item := range out.resp.Items[:20] {
					if item.Status != StatusUnknown || item.ErrorCode == nil || *item.ErrorCode != fault.RenameOutcomeUnknown || item.ActualName != nil {
						t.Fatalf("unexpected unknown item: %+v", item)
					}
				}
				for _, item := range out.resp.Items[20:40] {
					if item.Status != StatusRenamed {
						t.Fatalf("in-flight group 1 should have been renamed: %+v", item)
					}
				}
				for _, item := range out.resp.Items[40:] {
					if item.Status != StatusSkipped || item.ErrorCode == nil || *item.ErrorCode != fault.Provider ||
						item.Details["reason"] != "RENAME_NOT_ATTEMPTED" ||
						item.Details["stop_reason"] != string(fault.RenameOutcomeUnknown) ||
						item.ActualName != nil {
						t.Fatalf("unattempted item shape mismatch: %+v", item)
					}
				}
				if drv.itemName("40") != "old-40" {
					t.Fatalf("unattempted item was modified: %s", drv.itemName("40"))
				}
			} else {
				if drv.groupCount() != 3 || out.resp.Status != ExecutionCompleted {
					t.Fatalf("expected 3 groups completed: groups=%d status=%s", drv.groupCount(), out.resp.Status)
				}
			}
		})
	}
}

func TestUnresolvedUnknownWaitsForOtherInFlightGroup(t *testing.T) {
	drv := newControlledBatchDriver(60)
	drv.unknownGroup = 0
	drv.unreadableAfter = true

	env, previewID, resCh := startControlled(t, context.Background(), drv)
	defer drv.releaseEverything()

	_ = waitNextInt(t, drv.startedCh)
	_ = waitNextInt(t, drv.startedCh)

	drv.releaseGroup(0)
	<-drv.metadataStarted
	drv.releaseMetadata()
	waitProcessed(t, env.execute, previewID, 20)

	// Group 1 is still gated: execution must remain busy and not return.
	if !env.manager.IsBusy("stable") {
		t.Fatal("connection must remain busy while group 1 is in flight")
	}
	if drv.groupCount() != 2 {
		t.Fatalf("no new group should start after unresolved unknown: %d", drv.groupCount())
	}
	select {
	case out := <-resCh:
		t.Fatalf("execution returned while group 1 was still in flight: %+v %v", out.resp, out.err)
	default:
	}

	drv.releaseGroup(1)
	out := <-resCh
	if out.err != nil || out.resp.Status != ExecutionIncomplete || drv.groupCount() != 2 {
		t.Fatalf("unexpected result: %+v %v", out.resp, out.err)
	}
	if env.manager.IsBusy("stable") {
		t.Fatal("connection should be released after all in-flight groups drain")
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
	preview, err := env.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   []string{"1", "2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := env.execute.Execute(context.Background(), preview.PreviewID)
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

func TestCallerCancellationContinuesSerialBatchExecution(t *testing.T) {
	drv := newControlledBatchDriver(41)
	drv.concurrency = 1

	ctx, cancel := context.WithCancel(context.Background())
	env, previewID, resCh := startControlled(t, ctx, drv)
	defer drv.releaseEverything()

	if g := waitNextInt(t, drv.startedCh); g != 0 {
		t.Fatalf("expected group 0, got %d", g)
	}
	cancel()

	select {
	case out := <-resCh:
		if !errors.Is(out.err, context.Canceled) {
			t.Fatalf("expected context.Canceled on caller disconnect, got %+v %v", out.resp, out.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("caller did not return promptly after cancellation")
	}

	if !env.manager.IsBusy("stable") {
		t.Fatal("connection must stay busy while background batch continues")
	}

	drv.releaseGroup(0)
	if g := waitNextInt(t, drv.startedCh); g != 1 {
		t.Fatalf("expected group 1 to continue after caller cancel, got %d", g)
	}
	drv.releaseGroup(1)
	if g := waitNextInt(t, drv.startedCh); g != 2 {
		t.Fatalf("expected group 2 to continue after caller cancel, got %d", g)
	}
	drv.releaseGroup(2)

	if err := env.execute.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if env.manager.IsBusy("stable") {
		t.Fatal("connection should be released after background execution completes")
	}
	if drv.groupCount() != 3 || drv.itemName("0") != "new-0" || drv.itemName("20") != "new-20" || drv.itemName("40") != "new-40" {
		t.Fatalf("unexpected post-cancel state: groups=%d 0=%s 20=%s 40=%s", drv.groupCount(), drv.itemName("0"), drv.itemName("20"), drv.itemName("40"))
	}
	prog, err := env.execute.Progress(previewID)
	if err != nil || prog.Phase != PhaseFinished || prog.Processed != 41 || prog.Total != 41 {
		t.Fatalf("expected finished progress after background completion: %+v %v", prog, err)
	}
}

func TestCallerCancellationContinuesConcurrentBatchAndPatchesCache(t *testing.T) {
	drv := newControlledBatchDriver(60)
	names := make(map[string]string, 60)
	for _, id := range drv.orderedIDs {
		names[fmt.Sprintf("old-%s", id)] = fmt.Sprintf("new-%s", id)
	}
	env := newTestEnv(t, drv, testEnvOptions{
		storageID:        "stable",
		canRename:        true,
		cacheDirectories: true,
		engine:           mappingEngine(names),
	})
	defer drv.releaseEverything()

	rootLoc := storage.RootLocation()
	if _, err := env.directories.ListDirectory(context.Background(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached}); err != nil {
		t.Fatal(err)
	}
	preview, err := env.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   drv.orderedIDs,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, execErr := env.execute.Execute(ctx, preview.PreviewID)
		errCh <- execErr
	}()

	_ = waitNextInt(t, drv.startedCh)
	_ = waitNextInt(t, drv.startedCh)
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("caller did not return promptly after cancellation")
	}

	drv.releaseGroup(0)
	drv.releaseGroup(1)
	if g := waitNextInt(t, drv.startedCh); g != 2 {
		t.Fatalf("expected group 2 to start after caller cancel, got %d", g)
	}
	drv.releaseGroup(2)

	if err := env.execute.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if env.manager.IsBusy("stable") {
		t.Fatal("connection should be released after completion")
	}
	if drv.groupCount() != 3 || drv.itemName("40") != "new-40" {
		t.Fatalf("expected all 3 groups to finish, groups=%d 40=%s", drv.groupCount(), drv.itemName("40"))
	}
	prog, err := env.execute.Progress(preview.PreviewID)
	if err != nil || prog.Phase != PhaseFinished || prog.Processed != 60 {
		t.Fatalf("expected PhaseFinished, got %+v %v", prog, err)
	}

	callsBefore := drv.listCalls
	listing, err := env.directories.ListDirectory(context.Background(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached})
	if err != nil {
		t.Fatal(err)
	}
	if drv.listCalls != callsBefore {
		t.Fatalf("expected patched cache hit after background completion, got %d -> %d list calls", callsBefore, drv.listCalls)
	}
	if listing.Items[59].Name != "new-59" {
		t.Fatalf("expected patched listing name new-59, got %s", listing.Items[59].Name)
	}
}

func TestConcurrentFailureDrainsInFlightWrites(t *testing.T) {
	for _, mode := range []string{"crash", "panic"} {
		t.Run(mode, func(t *testing.T) {
			drv := newControlledBatchDriver(60)
			if mode == "crash" {
				drv.crashGroup = 0
			} else {
				drv.panicGroup = 0
			}

			env, previewID, resCh := startControlled(t, context.Background(), drv)
			defer drv.releaseEverything()

			_ = waitNextInt(t, drv.startedCh)
			_ = waitNextInt(t, drv.startedCh)

			drv.releaseGroup(0)
			_ = waitNextInt(t, drv.finishedCh)
			time.Sleep(20 * time.Millisecond)

			if !env.manager.IsBusy("stable") {
				t.Fatal("connection must remain busy until group 1 drains")
			}
			if drv.groupCount() != 2 {
				t.Fatalf("group 2 must not start after interruption: %d", drv.groupCount())
			}

			drv.releaseGroup(1)
			out := <-resCh
			if out.err == nil {
				t.Fatalf("expected error on %s", mode)
			}
			if env.manager.IsBusy("stable") {
				t.Fatal("connection must be released after draining")
			}
			if drv.itemName("20") != "new-20" {
				t.Fatalf("in-flight group 1 should have finished writing: %s", drv.itemName("20"))
			}
			prog, err := env.execute.Progress(previewID)
			if err != nil || prog.Phase != PhaseFailed {
				t.Fatalf("expected PhaseFailed, got %+v %v", prog, err)
			}
		})
	}
}

func TestExecuteCachePatchAndInvalidationIntegration(t *testing.T) {
	drv := newStableDriver(map[string]string{"1": "alpha.txt", "2": "beta.txt"})
	drv.batchSize = 20
	env := newTestEnv(t, drv, testEnvOptions{
		storageID:        "stable",
		canRename:        true,
		cacheDirectories: true,
		engine:           mappingEngine(map[string]string{"alpha.txt": "alpha-new.txt"}),
	})

	// Prime the directory cache.
	rootLoc := storage.RootLocation()
	if _, err := env.directories.ListDirectory(context.Background(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached}); err != nil {
		t.Fatal(err)
	}
	if drv.listCalls != 1 {
		t.Fatalf("expected 1 list call, got %d", drv.listCalls)
	}

	// Preview reuses cached directory listing (still 1 list call).
	preview, err := env.preview.Preview(context.Background(), PreviewRequest{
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
	res, err := env.execute.Execute(context.Background(), preview.PreviewID)
	if err != nil || res.Status != ExecutionCompleted {
		t.Fatalf("execute failed: %+v %v", res, err)
	}
	if drv.verifyCalls != 1 {
		t.Fatalf("expected 1 verify read, got %d", drv.verifyCalls)
	}

	// Cached read after execute hits the patched cache without calling driver!
	callsBefore := drv.listCalls
	listing, err := env.directories.ListDirectory(context.Background(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached})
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
	if _, err := env2.directories.ListDirectory(context.Background(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached}); err != nil {
		t.Fatal(err)
	}
	p2, err := env2.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   []string{"2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	drv.loseResponse = true
	drv.unreadableAfter = true
	res2, err := env2.execute.Execute(context.Background(), p2.PreviewID)
	if err != nil || res2.Status != ExecutionIncomplete || res2.Items[0].Status != StatusUnknown {
		t.Fatalf("expected unknown execute result: %+v %v", res2, err)
	}
	// Cache must be empty after unknown write so next cached read hits driver.
	callsBefore = drv.listCalls
	if _, err := env2.directories.ListDirectory(context.Background(), "stable", rootLoc, directory.ListOptions{Mode: directory.ModeCached}); err != nil {
		t.Fatal(err)
	}
	if drv.listCalls != callsBefore+1 {
		t.Fatalf("expected cache miss after unknown write invalidation, listCalls=%d -> %d", callsBefore, drv.listCalls)
	}
}
