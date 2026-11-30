package rename

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/config"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/local"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rules"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

// memRepo is an in-memory storage.Repository for isolated rename tests.
type memRepo struct {
	mu    sync.Mutex
	state *storage.State
}

func (r *memRepo) Load() (*storage.State, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state == nil {
		return nil, nil
	}
	s := storage.CloneState(*r.state)
	return &s, nil
}

func (r *memRepo) Save(state storage.State) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := storage.CloneState(state)
	r.state = &s
	return nil
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type funcRuleEngine func(specs []rules.Spec, items []rules.Item) ([]string, error)

func (f funcRuleEngine) Apply(specs []rules.Spec, items []rules.Item) ([]string, error) {
	return f(specs, items)
}

func constantEngine(value string) RuleEngine {
	return funcRuleEngine(func(_ []rules.Spec, items []rules.Item) ([]string, error) {
		out := make([]string, len(items))
		for i := range items {
			out[i] = value
		}
		return out, nil
	})
}

func indexEngine() RuleEngine {
	return funcRuleEngine(func(_ []rules.Spec, items []rules.Item) ([]string, error) {
		out := make([]string, len(items))
		for i, item := range items {
			out[i] = strconv.Itoa(i) + "-" + item.Name
		}
		return out, nil
	})
}

func mappingEngine(mapping map[string]string) RuleEngine {
	return funcRuleEngine(func(_ []rules.Spec, items []rules.Item) ([]string, error) {
		out := make([]string, len(items))
		for i, item := range items {
			if mapped, ok := mapping[item.Name]; ok {
				out[i] = mapped
			} else {
				out[i] = item.Name
			}
		}
		return out, nil
	})
}

type testEnv struct {
	manager     *storage.Manager
	cache       *directory.Cache
	directories *directory.Service
	store       *PreviewStore
	preview     *PreviewService
	execute     *ExecuteService
	single      *SingleRenameService
	clock       *fakeClock
}

type testEnvOptions struct {
	writes           *scheduler.Scheduler
	storageID        string
	providerType     string
	canRename        bool
	cacheDirectories bool
	engine           RuleEngine
	storeOpts        StoreOptions
	execOpts         ExecuteOptions
	singleOpts       SingleOptions
}

func newTestEnv(t *testing.T, driver storage.Driver, opts testEnvOptions) *testEnv {
	t.Helper()
	storageID := opts.storageID
	if storageID == "" {
		storageID = "local"
	}
	providerType := opts.providerType
	if providerType == "" {
		providerType = driver.ProviderType()
	}
	clock := newFakeClock()
	if opts.storeOpts.Now == nil {
		opts.storeOpts.Now = clock.Now
	}
	if opts.execOpts.Now == nil {
		opts.execOpts.Now = clock.Now
	}

	reg, err := storage.NewRegistry([]storage.ProviderDefinition{{
		Info: storage.ProviderInfo{
			ProviderType: providerType,
			ConfigSchema: []byte(`{"type":"object"}`),
			ConfigFields: []storage.ConfigField{},
			Icon:         "computer",
			Locations:    []string{storage.LocationRoot, storage.LocationPath, storage.LocationID},
			CanRename:    opts.canRename,
		},
		CacheDirectories: opts.cacheDirectories,
		ValidateConfig: func(cfg map[string]any) (map[string]any, error) {
			return storage.CloneConfig(cfg), nil
		},
		DriverFactory: func(storage.Record, storage.AuthService) (storage.Driver, error) {
			return driver, nil
		},
	}})
	if err != nil {
		t.Fatal(err)
	}

	dirCache := directory.NewCache(config.CacheSettings{}, directory.CacheOptions{Now: clock.Now})
	store := NewPreviewStore(opts.storeOpts)
	rec := storage.Record{
		StorageID:    storageID,
		ProviderType: providerType,
		Name:         "Test Storage",
		Config:       map[string]any{},
		Revision:     1,
		Credentials:  map[string]string{},
	}
	state := storage.State{
		SchemaVersion:   storage.StateSchemaVersion,
		Preferences:     storage.DefaultPreferences(),
		Connections:     map[string]storage.Record{storageID: rec},
		ConnectionOrder: []string{storageID},
	}
	mgr := storage.NewManager(reg, &memRepo{}, state, rec, storage.ManagerOptions{
		CacheInvalidator: dirCache,
		OnReset:          store.Clear,
		Now:              clock.Now,
	})
	dirs := directory.NewService(mgr, dirCache, directory.ServiceOptions{})

	engine := opts.engine
	if engine == nil {
		ruleReg, regErr := rules.NewRegistry()
		if regErr != nil {
			t.Fatal(regErr)
		}
		engine = RegistryEngine{Registry: ruleReg}
	}

	previewSvc := NewPreviewService(mgr, dirs, engine, store, ServiceOptions{})
	writes := opts.writes
	if writes == nil {
		writes = scheduler.New(nil)
	}
	executeSvc := NewExecuteService(mgr, dirs, store, previewSvc, writes, opts.execOpts)
	singleSvc := NewSingleRenameService(mgr, dirs, writes, opts.singleOpts)

	return &testEnv{
		manager:     mgr,
		cache:       dirCache,
		directories: dirs,
		store:       store,
		preview:     previewSvc,
		execute:     executeSvc,
		single:      singleSvc,
		clock:       clock,
	}
}

func newLocalEnv(t *testing.T, root string, engine RuleEngine) *testEnv {
	t.Helper()
	drv, err := local.NewDriver(root)
	if err != nil {
		t.Fatal(err)
	}
	return newTestEnv(t, drv, testEnvOptions{
		storageID: "local",
		canRename: true,
		engine:    engine,
	})
}

type countingDriver struct {
	storage.Driver
	mu                sync.Mutex
	listCalls         int
	metadataManyCalls int
	onList            func()
}

func (d *countingDriver) ReadDirectory(ctx context.Context, loc storage.Location, opts storage.DirectoryReadOptions) (storage.DirectoryListing, error) {
	d.mu.Lock()
	d.listCalls++
	cb := d.onList
	d.mu.Unlock()
	if cb != nil {
		cb()
	}
	return d.Driver.ReadDirectory(ctx, loc, opts)
}

func (d *countingDriver) GetMetadataMany(ctx context.Context, fileIDs []string) ([]storage.FileItem, error) {
	d.mu.Lock()
	d.metadataManyCalls++
	d.mu.Unlock()
	return d.Driver.GetMetadataMany(ctx, fileIDs)
}

func TestPreviewEmptyRulesReadOnly(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "one.txt")
	if err := os.WriteFile(filePath, []byte("unchanged"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := newLocalEnv(t, root, nil)

	resp, err := env.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "local",
		FileIDs:   []string{"one.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Valid || len(resp.Items) != 1 {
		t.Fatalf("unexpected preview: %+v", resp)
	}
	item := resp.Items[0]
	if item.OriginalName != "one.txt" || item.NewName != "one.txt" || item.Changed || !item.Valid || item.Conflict || item.Error != nil || item.Details != nil {
		t.Fatalf("unexpected preview item: %+v", item)
	}
	data, err := os.ReadFile(filePath)
	if err != nil || string(data) != "unchanged" {
		t.Fatalf("preview modified file on disk: %q %v", string(data), err)
	}
}

func TestPreviewKnownDirectoryUsesSingleListing(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	base, err := local.NewDriver(root)
	if err != nil {
		t.Fatal(err)
	}
	drv := &countingDriver{Driver: base}
	env := newTestEnv(t, drv, testEnvOptions{storageID: "local", canRename: true})

	loc := storage.RootLocation()
	resp, err := env.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "local",
		Location:  &loc,
		FileIDs:   []string{"one.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Valid {
		t.Fatalf("expected valid preview: %+v", resp)
	}
	if drv.listCalls != 1 || drv.metadataManyCalls != 0 {
		t.Fatalf("expected 1 list call and 0 metadataMany calls, got list=%d meta=%d", drv.listCalls, drv.metadataManyCalls)
	}
}

func TestPreviewRequestOrderControlsRuleContextAndItems(t *testing.T) {
	for _, knownDir := range []bool{false, true} {
		name := "unknown-dir"
		if knownDir {
			name = "known-dir"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for _, f := range []string{"001.jpg", "002.jpg"} {
				if err := os.WriteFile(filepath.Join(root, f), []byte(f), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			env := newLocalEnv(t, root, indexEngine())
			var loc *storage.Location
			if knownDir {
				l := storage.RootLocation()
				loc = &l
			}
			resp, err := env.preview.Preview(context.Background(), PreviewRequest{
				StorageID: "local",
				Location:  loc,
				FileIDs:   []string{"002.jpg", "001.jpg"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !resp.Valid {
				t.Fatalf("expected valid preview: %+v", resp)
			}
			gotOrig := []string{resp.Items[0].OriginalName, resp.Items[1].OriginalName}
			gotNew := []string{resp.Items[0].NewName, resp.Items[1].NewName}
			if !slices.Equal(gotOrig, []string{"002.jpg", "001.jpg"}) ||
				!slices.Equal(gotNew, []string{"0-002.jpg", "1-001.jpg"}) {
				t.Fatalf("unexpected order: orig=%v new=%v", gotOrig, gotNew)
			}
		})
	}
}

func TestPreviewValidationErrorsAndConflicts(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"one.txt", "two.txt", "occupied.txt"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Duplicate file_ids -> VALIDATION_ERROR with PREVIEW_DUPLICATE_FILE_IDS.
	env := newLocalEnv(t, root, nil)
	_, err := env.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "local",
		FileIDs:   []string{"one.txt", "one.txt"},
	})
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.Validation || fe.Details["reason"] != "PREVIEW_DUPLICATE_FILE_IDS" ||
		!reflect.DeepEqual(fe.Details["file_ids"], []string{"one.txt"}) {
		t.Fatalf("expected PREVIEW_DUPLICATE_FILE_IDS, got %v", err)
	}

	// Missing item in requested directory -> PREVIEW_ITEMS_NOT_IN_DIRECTORY.
	rootLoc := storage.RootLocation()
	_, err = env.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "local",
		Location:  &rootLoc,
		FileIDs:   []string{"one.txt", "missing.txt"},
	})
	if !errors.As(err, &fe) || fe.Code != fault.Validation || fe.Details["reason"] != "PREVIEW_ITEMS_NOT_IN_DIRECTORY" ||
		!reflect.DeepEqual(fe.Details["file_ids"], []string{"missing.txt"}) {
		t.Fatalf("expected PREVIEW_ITEMS_NOT_IN_DIRECTORY, got %v", err)
	}

	// Directory allowed in preview.
	dirResp, err := env.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "local",
		FileIDs:   []string{"folder"},
	})
	if err != nil || !dirResp.Valid || dirResp.Items[0].OriginalName != "folder" {
		t.Fatalf("expected valid directory preview, got %+v %v", dirResp, err)
	}

	// Duplicate targets -> both items conflict with baseline conflict message.
	dupEnv := newLocalEnv(t, root, constantEngine("same.txt"))
	dupResp, err := dupEnv.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "local",
		FileIDs:   []string{"one.txt", "two.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if dupResp.Valid || !dupResp.Items[0].Conflict || !dupResp.Items[1].Conflict ||
		dupResp.Items[0].Error == nil || *dupResp.Items[0].Error != "目标名称出现重复" {
		t.Fatalf("expected duplicate target conflicts: %+v", dupResp)
	}

	// Existing file conflict (case-insensitive on local).
	existEnv := newLocalEnv(t, root, constantEngine("OCCUPIED.TXT"))
	existResp, err := existEnv.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "local",
		FileIDs:   []string{"one.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if existResp.Valid || !existResp.Items[0].Conflict {
		t.Fatalf("expected existing file conflict: %+v", existResp)
	}
}

func TestPreviewSameNameOwnersCaseRulesAndPermissions(t *testing.T) {
	drv := newStableDriver(map[string]string{
		"unselected": "same",
		"selected":   "same",
		"other":      "old",
	})
	env := newTestEnv(t, drv, testEnvOptions{
		storageID: "stable",
		canRename: true,
		engine:    mappingEngine(map[string]string{"same": "free", "old": "same"}),
	})
	rootLoc := storage.RootLocation()
	resp, err := env.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   []string{"selected", "other"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Valid || resp.Items[0].Conflict || !resp.Items[1].Conflict {
		t.Fatalf("expected other to conflict with unselected same-name owner: %+v", resp)
	}

	// Pre-existing duplicate remaining unchanged is valid.
	unchangedEnv := newTestEnv(t, drv, testEnvOptions{
		storageID: "stable",
		canRename: true,
		engine:    mappingEngine(map[string]string{}),
	})
	unchangedResp, err := unchangedEnv.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   []string{"selected"},
	})
	if err != nil || !unchangedResp.Valid || unchangedResp.Items[0].Conflict {
		t.Fatalf("unchanged duplicate name should remain valid: %+v %v", unchangedResp, err)
	}

	// Case-sensitive provider allows "x" and "X" in the same batch.
	caseDrv := newStableDriver(map[string]string{"1": "A", "2": "B"})
	caseEnv := newTestEnv(t, caseDrv, testEnvOptions{
		storageID: "stable",
		canRename: true,
		engine:    mappingEngine(map[string]string{"A": "x", "B": "X"}),
	})
	caseResp, err := caseEnv.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   []string{"1", "2"},
	})
	if err != nil || !caseResp.Valid {
		t.Fatalf("expected case-sensitive targets to be valid: %+v %v", caseResp, err)
	}

	// Item with can_rename: false cannot be renamed even via target_name.
	canRenameFalse := false
	caseDrv.setCanRename("1", &canRenameFalse)
	target := "renamed"
	permResp, err := caseEnv.preview.Preview(context.Background(), PreviewRequest{
		StorageID:  "stable",
		Location:   &rootLoc,
		FileIDs:    []string{"1"},
		TargetName: &target,
	})
	if err != nil {
		t.Fatal(err)
	}
	if permResp.Valid || permResp.Items[0].Valid || permResp.Items[0].Error == nil ||
		!strings.Contains(*permResp.Items[0].Error, "permissions") ||
		permResp.Items[0].Details["reason"] != "ITEM_RENAME_UNAVAILABLE" {
		t.Fatalf("expected permission failure: %+v", permResp)
	}

	// Provider without can_rename rejects preview.
	roEnv := newTestEnv(t, caseDrv, testEnvOptions{storageID: "stable", canRename: false})
	_, err = roEnv.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "stable",
		Location:  &rootLoc,
		FileIDs:   []string{"1"},
	})
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.Validation {
		t.Fatalf("expected validation error for non-renamable storage, got %v", err)
	}
}

func TestPreviewConcurrentResetAndRevisionChangeFence(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	base, err := local.NewDriver(root)
	if err != nil {
		t.Fatal(err)
	}
	var env *testEnv
	drv := &countingDriver{
		Driver: base,
		onList: func() {
			// Simulate a concurrent factory reset while Evaluate is in flight.
			if env != nil {
				_, _ = env.manager.Reset()
			}
		},
	}
	env = newTestEnv(t, drv, testEnvOptions{storageID: "local", canRename: true})

	// Create an existing preview before the failing replacement.
	loc := storage.RootLocation()
	_, err = env.preview.Preview(context.Background(), PreviewRequest{
		StorageID: "local",
		Location:  &loc,
		FileIDs:   []string{"one.txt"},
	})
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
		t.Fatalf("expected STORAGE_CONNECTION_CHANGED after concurrent reset, got %v", err)
	}

	// Verify SaveIfEpoch itself rejects a stale epoch even if Revision matched.
	store := NewPreviewStore(StoreOptions{})
	epoch := store.Epoch()
	store.Clear()
	if _, saved := store.SaveIfEpoch(epoch, PreviewRequest{StorageID: "local", FileIDs: []string{"one.txt"}}, nil, true, nil, 1, nil); saved {
		t.Fatal("SaveIfEpoch must reject stale epoch after Clear")
	}
}

func TestPreviewStoreExpiryPurgeReleaseAndIsolation(t *testing.T) {
	clock := newFakeClock()
	ttl := 10 * time.Minute
	store := NewPreviewStore(StoreOptions{TTL: &ttl, Now: clock.Now})
	src := storage.FileItem{ID: "one.txt", Name: "one.txt", Path: "one.txt"}
	req := PreviewRequest{StorageID: "local", FileIDs: []string{"one.txt"}}
	items := []PreviewItem{{FileID: "one.txt", OriginalName: "one.txt", NewName: "one.txt", Valid: true}}

	first := store.Save(req, items, true, []storage.FileItem{src}, 1)
	// Mutating returned response must not affect stored snapshot.
	first.Items[0].NewName = "tampered.txt"
	got, err := store.Get(first.PreviewID)
	if err != nil || got.Response.Items[0].NewName != "one.txt" {
		t.Fatalf("stored snapshot was mutated: %+v %v", got, err)
	}

	// Cross-storage Release must not delete snapshot.
	store.Release(first.PreviewID, "other")
	if _, err := store.Get(first.PreviewID); err != nil {
		t.Fatalf("cross-storage release removed snapshot: %v", err)
	}

	// Advance 5 minutes and create a second snapshot; advance 5 more so only first expires.
	clock.Advance(5 * time.Minute)
	second := store.Save(req, items, true, []storage.FileItem{src}, 1)
	clock.Advance(5 * time.Minute)

	// Direct Get on expired snapshot returns PREVIEW_EXPIRED.
	_, err = store.Get(first.PreviewID)
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.PreviewExpired {
		t.Fatalf("expected PREVIEW_EXPIRED, got %v", err)
	}
	// Second get after eviction returns PREVIEW_NOT_FOUND.
	_, err = store.Get(first.PreviewID)
	if !errors.As(err, &fe) || fe.Code != fault.PreviewNotFound {
		t.Fatalf("expected PREVIEW_NOT_FOUND after eviction, got %v", err)
	}

	// Live snapshot survives PurgeExpired.
	store.PurgeExpired()
	if _, err := store.Get(second.PreviewID); err != nil {
		t.Fatalf("live snapshot should survive PurgeExpired: %v", err)
	}

	// Idempotent Release removes matching storage snapshot.
	store.Release(second.PreviewID, "local")
	store.Release(second.PreviewID, "local")
	_, err = store.Get(second.PreviewID)
	if !errors.As(err, &fe) || fe.Code != fault.PreviewNotFound {
		t.Fatalf("expected PREVIEW_NOT_FOUND after Release, got %v", err)
	}
}
