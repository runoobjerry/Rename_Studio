package directory

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/config"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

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
	cp := storage.CloneState(*r.state)
	return &cp, nil
}

func (r *memRepo) Save(st storage.State) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := storage.CloneState(st)
	r.state = &cp
	return nil
}

type pauseGate struct {
	started chan struct{}
	resume  chan struct{}
	err     error
}

func newPauseGate(err error) *pauseGate {
	return &pauseGate{
		started: make(chan struct{}),
		resume:  make(chan struct{}),
		err:     err,
	}
}

type mockCloudDriver struct {
	mu           sync.Mutex
	providerType string
	calls        int
	name         string
	pathID       string
	empty        bool
	isDirectory  bool
	fail         bool
	nextGate     *pauseGate
	lastOpts     storage.DirectoryReadOptions
	customRead   func(ctx context.Context, loc storage.Location, opts storage.DirectoryReadOptions) (storage.DirectoryListing, error)
}

func newMockCloudDriver(providerType string) *mockCloudDriver {
	if providerType == "" {
		providerType = "fixture_cloud"
	}
	return &mockCloudDriver{
		providerType: providerType,
		name:         "original",
		pathID:       "folder",
	}
}

func (d *mockCloudDriver) ProviderType() string { return d.providerType }

func (d *mockCloudDriver) Calls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

func (d *mockCloudDriver) SetName(name string) {
	d.mu.Lock()
	d.name = name
	d.mu.Unlock()
}

func (d *mockCloudDriver) SetPathID(id string) {
	d.mu.Lock()
	d.pathID = id
	d.mu.Unlock()
}

func (d *mockCloudDriver) SetFail(fail bool) {
	d.mu.Lock()
	d.fail = fail
	d.mu.Unlock()
}

func (d *mockCloudDriver) ArmPause(err error) *pauseGate {
	gate := newPauseGate(err)
	d.mu.Lock()
	d.nextGate = gate
	d.mu.Unlock()
	return gate
}

func (d *mockCloudDriver) ReadDirectory(
	ctx context.Context,
	loc storage.Location,
	opts storage.DirectoryReadOptions,
) (storage.DirectoryListing, error) {
	d.mu.Lock()
	d.calls++
	d.lastOpts = opts
	custom := d.customRead
	fail := d.fail
	name := d.name
	pathID := d.pathID
	empty := d.empty
	isDir := d.isDirectory
	gate := d.nextGate
	d.nextGate = nil
	providerType := d.providerType
	d.mu.Unlock()

	if custom != nil {
		return custom(ctx, loc, opts)
	}
	if fail {
		return storage.DirectoryListing{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Incomplete directory",
		}
	}

	canonical := loc
	if canonical.Kind == storage.LocationPath {
		canonical = storage.IDLocation(pathID)
	}
	if canonical == storage.IDLocation("root-id") {
		canonical = storage.RootLocation()
	}
	dirID := "root-id"
	if canonical.Kind != storage.LocationRoot {
		dirID = canonical.Value
	}

	if gate != nil {
		close(gate.started)
		<-gate.resume
		if gate.err != nil {
			return storage.DirectoryListing{}, gate.err
		}
	}

	var items []storage.FileItem
	if empty {
		items = []storage.FileItem{}
	} else {
		items = []storage.FileItem{{
			ID:          "item",
			Name:        name,
			Path:        name,
			ParentPath:  "",
			IsDirectory: isDir,
		}}
	}

	var parentLoc *storage.Location
	breadcrumbs := []storage.DirectoryBreadcrumb{{Name: "Root", Location: storage.RootLocation()}}
	if canonical.Kind != storage.LocationRoot {
		root := storage.RootLocation()
		parentLoc = &root
		breadcrumbs = append(breadcrumbs, storage.DirectoryBreadcrumb{Name: "Folder", Location: canonical})
	}
	return storage.DirectoryListing{
		RootID:         "root-id",
		Provider:       providerType,
		Path:           "",
		ParentPath:     nil,
		Items:          items,
		Location:       &canonical,
		ParentLocation: parentLoc,
		Breadcrumbs:    breadcrumbs,
		DirectoryID:    &dirID,
	}, nil
}

func (d *mockCloudDriver) ListDirectory(ctx context.Context, loc storage.Location) (storage.DirectoryListing, error) {
	return d.ReadDirectory(ctx, loc, storage.DirectoryReadOptions{})
}

func (d *mockCloudDriver) GetMetadata(context.Context, string) (storage.FileItem, error) {
	return storage.FileItem{}, errors.New("not implemented")
}
func (d *mockCloudDriver) GetMetadataMany(context.Context, []string) ([]storage.FileItem, error) {
	return nil, errors.New("not implemented")
}
func (d *mockCloudDriver) GetSingleMetadata(context.Context, string) (storage.RenameFile, error) {
	return storage.RenameFile{}, errors.New("not implemented")
}
func (d *mockCloudDriver) Rename(context.Context, string, string) (storage.FileItem, error) {
	return storage.FileItem{}, errors.New("not implemented")
}
func (d *mockCloudDriver) RenameSingle(context.Context, string, string) (storage.RenameFile, error) {
	return storage.RenameFile{}, errors.New("not implemented")
}
func (d *mockCloudDriver) RenameItem(context.Context, storage.FileItem, string) (storage.FileItem, error) {
	return storage.FileItem{}, errors.New("not implemented")
}
func (d *mockCloudDriver) ValidateName(string) *storage.NameValidationIssue { return nil }
func (d *mockCloudDriver) ValidateTargetName(storage.FileItem, string) *storage.NameValidationIssue {
	return nil
}
func (d *mockCloudDriver) NormalizeName(name string) string { return name }
func (d *mockCloudDriver) Close() error                     { return nil }

func storageServicesFor(
	t *testing.T,
	drivers map[string]*mockCloudDriver,
	cacheDirectories bool,
	cache *Cache,
) (*storage.Manager, *Service) {
	t.Helper()
	defs := make([]storage.ProviderDefinition, 0, len(drivers))
	conns := make(map[string]storage.Record, len(drivers))
	order := make([]string, 0, len(drivers))
	seenTypes := make(map[string]bool)

	var defaultRec storage.Record
	first := true
	for storageID, drv := range drivers {
		if !seenTypes[drv.providerType] {
			seenTypes[drv.providerType] = true
			driverInst := drv
			defs = append(defs, storage.ProviderDefinition{
				Info: storage.ProviderInfo{
					ProviderType: drv.providerType,
					Locations:    []string{storage.LocationRoot, storage.LocationID, storage.LocationPath},
					CanRename:    true,
				},
				CacheDirectories: cacheDirectories,
				DriverFactory: func(storage.Record, storage.AuthService) (storage.Driver, error) {
					return driverInst, nil
				},
			})
		}
		rec := storage.Record{
			StorageID:    storageID,
			ProviderType: drv.providerType,
			Name:         storageID,
			Config:       map[string]any{},
			Revision:     1,
			Credentials:  map[string]string{},
		}
		conns[storageID] = rec
		order = append(order, storageID)
		if first {
			defaultRec = rec
			first = false
		}
	}

	reg, err := storage.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	if cache == nil {
		cache = NewCache(config.CacheSettings{}, CacheOptions{})
	}
	st := storage.State{
		SchemaVersion:   storage.StateSchemaVersion,
		Preferences:     storage.DefaultPreferences(),
		Connections:     conns,
		ConnectionOrder: order,
	}
	mgr := storage.NewManager(reg, &memRepo{}, st, defaultRec, storage.ManagerOptions{
		CacheInvalidator: cache,
	})
	return mgr, NewService(mgr, cache, ServiceOptions{})
}

func waitChan(t *testing.T, ch <-chan struct{}, desc string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", desc)
	}
}

func waitForWaiters(t *testing.T, svc *Service, key DirectoryKey, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		svc.cache.mu.Lock()
		fl := svc.flights[key]
		got := 0
		if fl != nil {
			got = fl.waiters
		}
		svc.cache.mu.Unlock()
		if got >= want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d waiters on %+v", want, key)
}

func activeFlightCount(svc *Service) int {
	svc.cache.mu.Lock()
	defer svc.cache.mu.Unlock()
	return len(svc.flights)
}

func assertFaultCode(t *testing.T, err error, code fault.Code) {
	t.Helper()
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != code {
		t.Fatalf("got error %v, want fault code %s", err, code)
	}
}

func TestExpiryBasedOnReadTimeAndHitsAreIsolated(t *testing.T) {
	cases := []struct {
		name  string
		empty bool
		ttl   time.Duration
	}{
		{name: "non-empty", empty: false, ttl: 600 * time.Second},
		{name: "empty", empty: true, ttl: 30 * time.Second},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clock := newFakeClock(10)
			cache := NewCache(config.CacheSettings{}, CacheOptions{Now: clock.Now})
			drv := newMockCloudDriver("fixture_cloud")
			drv.empty = tc.empty
			_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, cache)

			wantLen := 1
			if tc.empty {
				wantLen = 0
			}
			first, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(first.Items) != wantLen {
				t.Fatalf("first read returned %d items, want %d", len(first.Items), wantLen)
			}
			var originalName string
			if !tc.empty {
				originalName = first.Items[0].Name
				first.Items[0].Name += "-mutated"
			}

			clock.Advance(tc.ttl - time.Second)
			// Explicit root ID shares canonical root entry.
			hit, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation("root-id"), ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(hit.Items) != wantLen {
				t.Fatalf("expected %d items, got %d", wantLen, len(hit.Items))
			}
			if !tc.empty && hit.Items[0].Name != originalName {
				t.Fatalf("cached item name = %q, want %q", hit.Items[0].Name, originalName)
			}
			if drv.Calls() != 1 {
				t.Fatalf("expected 1 driver call, got %d", drv.Calls())
			}
			if cache.Ancestor("cloud", 1, "root-id", false) == nil {
				t.Fatalf("expected root-id ancestor hit")
			}
			if cache.Ancestor("cloud", 1, "", true) == nil {
				t.Fatalf("expected RootLocation ancestor hit")
			}
			if cache.Ancestor("other", 1, "root-id", false) != nil {
				t.Fatalf("expected other storage isolation")
			}
			if cache.Ancestor("cloud", 2, "root-id", false) != nil {
				t.Fatalf("expected revision isolation")
			}

			clock.Advance(time.Second)
			if cache.Ancestor("cloud", 1, "root-id", false) != nil || cache.Ancestor("cloud", 1, "", true) != nil {
				t.Fatalf("expected ancestors to expire at exact TTL boundary")
			}
			if _, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{}); err != nil {
				t.Fatal(err)
			}
			if drv.Calls() != 2 {
				t.Fatalf("expected 2 driver calls after expiry, got %d", drv.Calls())
			}
		})
	}
}

func TestOtherStorageCanReadRefreshAndWriteWhileReadIsPending(t *testing.T) {
	firstDrv := newMockCloudDriver("fixture_cloud")
	otherDrv := newMockCloudDriver("fixture_other")
	mgr, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": firstDrv, "other": otherDrv}, true, nil)

	root := storage.RootLocation()
	gate := firstDrv.ArmPause(nil)

	type listResult struct {
		listing storage.DirectoryListing
		err     error
	}
	pendingCh := make(chan listResult, 1)
	go func() {
		l, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
		pendingCh <- listResult{l, err}
	}()

	waitChan(t, gate.started, "first driver start")

	if _, err := svc.ListDirectory(context.Background(), "other", root, ListOptions{Mode: ModeRefresh}); err != nil {
		t.Fatal(err)
	}
	guard, err := mgr.AcquireExecution("other", 1)
	if err != nil {
		t.Fatal(err)
	}
	err = svc.WithWrite("other", 1, NewRenameCacheScope(), func() error {
		l, err := svc.ListDirectory(context.Background(), "other", root, ListOptions{})
		if err != nil {
			return err
		}
		if l.Revision == nil || *l.Revision != 1 {
			t.Fatalf("unexpected revision: %v", l.Revision)
		}
		return nil
	})
	guard.Release()
	if err != nil {
		t.Fatal(err)
	}
	svc.Cache().InvalidateConnection("other")

	select {
	case <-pendingCh:
		t.Fatalf("cloud read finished unexpectedly early")
	default:
	}

	close(gate.resume)
	res := <-pendingCh
	if res.err != nil {
		t.Fatal(res.err)
	}
	cached, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cached, res.listing) || firstDrv.Calls() != 1 {
		t.Fatalf("expected cloud cache hit with 1 call, got calls=%d", firstDrv.Calls())
	}
}

func TestCancellingOneWaiterPreservesSharedReadAndCache(t *testing.T) {
	drv := newMockCloudDriver("fixture_cloud")
	_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)

	root := storage.RootLocation()
	key := DirectoryKey{"cloud", 1, root}
	gate := drv.ArmPause(nil)

	ctx1, cancel1 := context.WithCancel(context.Background())
	err1Ch := make(chan error, 1)
	go func() {
		_, err := svc.ListDirectory(ctx1, "cloud", root, ListOptions{})
		err1Ch <- err
	}()
	waitChan(t, gate.started, "flight start")

	type listRes struct {
		listing storage.DirectoryListing
		err     error
	}
	res2Ch := make(chan listRes, 1)
	go func() {
		l, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
		res2Ch <- listRes{l, err}
	}()
	waitForWaiters(t, svc, key, 2)

	cancel1()
	if err := <-err1Ch; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for waiter 1, got %v", err)
	}
	select {
	case <-res2Ch:
		t.Fatalf("waiter 2 should still be waiting")
	default:
	}

	close(gate.resume)
	res2 := <-res2Ch
	if res2.err != nil {
		t.Fatal(res2.err)
	}

	cached, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cached, res2.listing) || activeFlightCount(svc) != 0 || drv.Calls() != 1 {
		t.Fatalf("unexpected post-flight state: flights=%d calls=%d", activeFlightCount(svc), drv.Calls())
	}
}

func TestAbandonedSharedReadNeitherPublishesNorEvictsCacheAndCleansUp(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(fmt.Sprintf("failure=%v", failure), func(t *testing.T) {
			drv := newMockCloudDriver("fixture_cloud")
			_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)
			root := storage.RootLocation()
			other := storage.IDLocation("other")
			key := DirectoryKey{"cloud", 1, root}
			// Pre-populate an unrelated cached listing to prove an abandoned root failure does not evict it.
			if _, err := svc.ListDirectory(context.Background(), "cloud", other, ListOptions{}); err != nil {
				t.Fatal(err)
			}

			var pauseErr error
			if failure {
				pauseErr = &fault.Error{Code: fault.NotFound, Message: "Gone"}
			}
			gate := drv.ArmPause(pauseErr)

			ctx1, cancel1 := context.WithCancel(context.Background())
			err1Ch := make(chan error, 1)
			go func() {
				_, err := svc.ListDirectory(ctx1, "cloud", root, ListOptions{})
				err1Ch <- err
			}()
			waitChan(t, gate.started, "flight start")

			svc.cache.mu.Lock()
			fl := svc.flights[key]
			svc.cache.mu.Unlock()

			ctx2, cancel2 := context.WithCancel(context.Background())
			err2Ch := make(chan error, 1)
			go func() {
				_, err := svc.ListDirectory(ctx2, "cloud", root, ListOptions{})
				err2Ch <- err
			}()
			waitForWaiters(t, svc, key, 2)

			cancel1()
			if err := <-err1Ch; !errors.Is(err, context.Canceled) {
				t.Fatalf("waiter 1 err=%v", err)
			}
			if activeFlightCount(svc) != 1 {
				t.Fatalf("flight should still exist while waiter 2 is waiting")
			}

			cancel2()
			if err := <-err2Ch; !errors.Is(err, context.Canceled) {
				t.Fatalf("waiter 2 err=%v", err)
			}
			if activeFlightCount(svc) != 0 {
				t.Fatalf("abandoned flight should be unregistered immediately")
			}

			close(gate.resume)
			waitChan(t, fl.doneCh, "abandoned flight completion")

			if _, ok := svc.Cache().Get(key); ok {
				t.Fatalf("abandoned read must not populate cache")
			}
			if _, ok := svc.Cache().Get(DirectoryKey{"cloud", 1, other}); !ok {
				t.Fatalf("abandoned read must not evict existing cached listings")
			}
			drv.SetName("fresh")
			got, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got.Items[0].Name != "fresh" || drv.Calls() != 3 || activeFlightCount(svc) != 0 {
				t.Fatalf("unexpected fresh read: name=%s calls=%d flights=%d", got.Items[0].Name, drv.Calls(), activeFlightCount(svc))
			}
		})
	}
}

func TestOldTaskCompletionCannotUnregisterReplacementFlight(t *testing.T) {
	for _, interruption := range []string{"refresh", "cancel"} {
		t.Run(interruption, func(t *testing.T) {
			drv := newMockCloudDriver("fixture_cloud")
			_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)
			root := storage.RootLocation()
			key := DirectoryKey{"cloud", 1, root}

			oldGate := drv.ArmPause(nil)
			oldCtx, cancelOld := context.WithCancel(context.Background())
			defer cancelOld()
			oldErrCh := make(chan error, 1)
			go func() {
				_, err := svc.ListDirectory(oldCtx, "cloud", root, ListOptions{})
				oldErrCh <- err
			}()
			waitChan(t, oldGate.started, "old flight start")

			svc.cache.mu.Lock()
			oldFlight := svc.flights[key]
			svc.cache.mu.Unlock()

			if interruption == "cancel" {
				cancelOld()
				if err := <-oldErrCh; !errors.Is(err, context.Canceled) {
					t.Fatalf("expected cancel, got %v", err)
				}
			} else {
				if _, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation("other"), ListOptions{Mode: ModeRefresh}); err != nil {
					t.Fatal(err)
				}
			}

			repGate := drv.ArmPause(nil)
			drv.SetName("replacement")
			type listRes struct {
				listing storage.DirectoryListing
				err     error
			}
			repCh := make(chan listRes, 1)
			go func() {
				l, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
				repCh <- listRes{l, err}
			}()
			waitChan(t, repGate.started, "replacement start")

			svc.cache.mu.Lock()
			repFlight := svc.flights[key]
			svc.cache.mu.Unlock()

			// Finish old flight while replacement flight is still active.
			close(oldGate.resume)
			waitChan(t, oldFlight.doneCh, "old flight done")
			if interruption != "cancel" {
				if err := <-oldErrCh; err != nil {
					t.Fatal(err)
				}
			}

			svc.cache.mu.Lock()
			curFlight := svc.flights[key]
			svc.cache.mu.Unlock()
			if curFlight != repFlight {
				t.Fatalf("old task unregistered replacement flight")
			}

			followerCh := make(chan listRes, 1)
			go func() {
				l, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
				followerCh <- listRes{l, err}
			}()
			waitForWaiters(t, svc, key, 2)

			close(repGate.resume)
			repRes := <-repCh
			folRes := <-followerCh
			if repRes.err != nil || folRes.err != nil {
				t.Fatalf("replacement err=%v follower err=%v", repRes.err, folRes.err)
			}
			if !reflect.DeepEqual(repRes.listing, folRes.listing) || repRes.listing.Items[0].Name != "replacement" {
				t.Fatalf("unexpected replacement result: %+v", repRes.listing)
			}
			wantCalls := 3
			if interruption == "cancel" {
				wantCalls = 2
			}
			if drv.Calls() != wantCalls || activeFlightCount(svc) != 0 {
				t.Fatalf("calls=%d want=%d flights=%d", drv.Calls(), wantCalls, activeFlightCount(svc))
			}
		})
	}
}

func TestUnknownRootAliasCannotOverwriteOrEvictExistingCanonicalResult(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(fmt.Sprintf("failure=%v", failure), func(t *testing.T) {
			drv := newMockCloudDriver("fixture_cloud")
			_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)

			var pauseErr error
			if failure {
				pauseErr = &fault.Error{Code: fault.NotFound, Message: "Old failure"}
			}
			gate := drv.ArmPause(pauseErr)

			type listRes struct {
				listing storage.DirectoryListing
				err     error
			}
			oldCh := make(chan listRes, 1)
			go func() {
				l, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{})
				oldCh <- listRes{l, err}
			}()
			waitChan(t, gate.started, "old root read")

			drv.SetName("fresh")
			latest, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation("root-id"), ListOptions{})
			if err != nil {
				t.Fatal(err)
			}

			close(gate.resume)
			oldRes := <-oldCh
			if failure {
				assertFaultCode(t, oldRes.err, fault.NotFound)
			} else if oldRes.err != nil || oldRes.listing.Items[0].Name != "original" {
				t.Fatalf("unexpected old result: %+v %v", oldRes.listing, oldRes.err)
			}

			gotRoot, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			gotID, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation("root-id"), ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gotRoot, latest) || !reflect.DeepEqual(gotID, latest) || drv.Calls() != 2 {
				t.Fatalf("canonical result was overwritten or evicted: calls=%d", drv.Calls())
			}
		})
	}
}

func TestRevisionChangeRejectsPendingResultWithoutPublishing(t *testing.T) {
	drv := newMockCloudDriver("fixture_cloud")
	mgr, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)
	gate := drv.ArmPause(nil)

	oldErrCh := make(chan error, 1)
	go func() {
		_, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{})
		oldErrCh <- err
	}()
	waitChan(t, gate.started, "old read start")

	// Trigger a real revision bump via storage.Manager.Update.
	if _, err := mgr.Update("cloud", storage.UpdateRequest{Config: map[string]any{"v": 2}}); err != nil {
		t.Fatal(err)
	}
	drv.SetName("new connection")
	latest, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{})
	if err != nil {
		t.Fatal(err)
	}

	close(gate.resume)
	assertFaultCode(t, <-oldErrCh, fault.StorageChanged)

	if _, ok := svc.Cache().Get(DirectoryKey{"cloud", 1, storage.RootLocation()}); ok {
		t.Fatalf("stale revision must not be cached")
	}
	cached, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cached, latest) || latest.Revision == nil || *latest.Revision != 2 || drv.Calls() != 2 {
		t.Fatalf("unexpected latest=%+v calls=%d", latest, drv.Calls())
	}
}

func TestVerifyReadsLiveWithoutJoiningOrReplacingBrowseCache(t *testing.T) {
	drv := newMockCloudDriver("fixture_cloud")
	_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)
	root := storage.RootLocation()
	gate := drv.ArmPause(nil)

	type listRes struct {
		listing storage.DirectoryListing
		err     error
	}
	oldCh := make(chan listRes, 1)
	go func() {
		l, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
		oldCh <- listRes{l, err}
	}()
	waitChan(t, gate.started, "cached read start")

	drv.SetName("verified")
	verified, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{Mode: ModeVerify})
	if err != nil {
		t.Fatal(err)
	}
	if verified.Items[0].Name != "verified" {
		t.Fatalf("unexpected verify name: %s", verified.Items[0].Name)
	}
	if _, ok := svc.Cache().Get(DirectoryKey{"cloud", 1, root}); ok {
		t.Fatalf("verify read must not populate browse cache")
	}

	close(gate.resume)
	oldRes := <-oldCh
	if oldRes.err != nil || oldRes.listing.Items[0].Name != "original" {
		t.Fatalf("unexpected old result: %+v %v", oldRes.listing, oldRes.err)
	}

	cached, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cached, oldRes.listing) || drv.Calls() != 2 {
		t.Fatalf("expected browse cache hit with calls=2, got calls=%d", drv.Calls())
	}

	drv.SetName("newer")
	verified2, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{Mode: ModeVerify})
	if err != nil || verified2.Items[0].Name != "newer" {
		t.Fatalf("unexpected second verify: %+v %v", verified2, err)
	}
	cached2, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
	if err != nil || !reflect.DeepEqual(cached2, oldRes.listing) {
		t.Fatalf("second verify must not alter browse cache")
	}

	refreshed, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{Mode: ModeRefresh})
	if err != nil {
		t.Fatal(err)
	}
	cached3, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
	if err != nil || !reflect.DeepEqual(cached3, refreshed) || !reflect.DeepEqual(refreshed, verified2) || drv.Calls() != 4 {
		t.Fatalf("refresh should replace cache, calls=%d", drv.Calls())
	}
}

func TestLateCachedReadPreservesPatchedParentAndRenamedFolderInvalidation(t *testing.T) {
	for _, isFolder := range []bool{false, true} {
		t.Run(fmt.Sprintf("is_folder=%v", isFolder), func(t *testing.T) {
			clock := newFakeClock(10)
			cache := NewCache(config.CacheSettings{}, CacheOptions{Now: clock.Now})
			drv := newMockCloudDriver("fixture_cloud")
			drv.isDirectory = isFolder
			mgr, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, cache)

			root := storage.RootLocation()
			child := storage.IDLocation("item")

			oldGate := drv.ArmPause(nil)
			type listRes struct {
				listing storage.DirectoryListing
				err     error
			}
			oldCh := make(chan listRes, 1)
			go func() {
				l, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
				oldCh <- listRes{l, err}
			}()
			waitChan(t, oldGate.started, "old read start")

			if _, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation("root-id"), ListOptions{}); err != nil {
				t.Fatal(err)
			}
			if isFolder {
				childListing, err := svc.ListDirectory(context.Background(), "cloud", child, ListOptions{})
				if err != nil {
					t.Fatal(err)
				}
				for _, spec := range []struct {
					id       string
					complete bool
				}{{"grandchild", true}, {"missing-ancestry", false}} {
					loc := storage.IDLocation(spec.id)
					desc := storage.CloneDirectoryListing(childListing)
					desc.DirectoryID = strPtr(spec.id)
					desc.Location = &loc
					desc.ParentLocation = locPtr(child)
					if spec.complete {
						desc.Breadcrumbs = append(desc.Breadcrumbs, storage.DirectoryBreadcrumb{Name: "Nested", Location: loc})
					} else {
						desc.Breadcrumbs = nil
					}
					cache.Put(DirectoryKey{"cloud", 1, loc}, desc, nil)
				}
			}

			deadline, ok := cache.ExpiresAt(DirectoryKey{"cloud", 1, root})
			if !ok {
				t.Fatalf("expected root deadline")
			}

			clock.Set(time.Unix(20, 0).UTC())
			scope := NewRenameCacheScope()
			guard, err := mgr.AcquireExecution("cloud", 1)
			if err != nil {
				t.Fatal(err)
			}

			var duringGate *pauseGate
			duringCh := make(chan listRes, 1)
			err = svc.WithWrite("cloud", 1, scope, func() error {
				duringGate = drv.ArmPause(nil)
				go func() {
					l, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
					duringCh <- listRes{l, err}
				}()
				waitChan(t, duringGate.started, "during-write read start")
				scope.ObserveFile("item", root, "original", storage.RenameFile{
					ID:             "item",
					Name:           "renamed",
					IsDirectory:    isFolder,
					ParentLocation: locPtr(root),
				}, true)
				return nil
			})
			guard.Release()
			if err != nil {
				t.Fatal(err)
			}

			close(oldGate.resume)
			close(duringGate.resume)
			oldRes := <-oldCh
			duringRes := <-duringCh
			if oldRes.err != nil || oldRes.listing.Items[0].Name != "original" {
				t.Fatalf("old read unexpected: %+v %v", oldRes.listing, oldRes.err)
			}
			if duringRes.err != nil || duringRes.listing.Items[0].Name != "original" {
				t.Fatalf("during-write read unexpected: %+v %v", duringRes.listing, duringRes.err)
			}

			after, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
			if err != nil || after.Items[0].Name != "renamed" {
				t.Fatalf("expected patched parent 'renamed', got %+v %v", after, err)
			}
			gotDeadline, _ := cache.ExpiresAt(DirectoryKey{"cloud", 1, root})
			if !gotDeadline.Equal(deadline) {
				t.Fatalf("deadline changed: %v vs %v", gotDeadline, deadline)
			}
			if isFolder {
				if _, ok := cache.Get(DirectoryKey{"cloud", 1, child}); ok {
					t.Fatalf("renamed folder should be invalidated")
				}
				for _, fid := range []string{"grandchild", "missing-ancestry"} {
					if _, ok := cache.Get(DirectoryKey{"cloud", 1, storage.IDLocation(fid)}); ok {
						t.Fatalf("descendant/unindexed %s should be invalidated", fid)
					}
				}
				if cache.Ancestor("cloud", 1, "item", false) != nil {
					t.Fatalf("renamed folder ancestor should be cleared")
				}
			}
			wantCalls := 3
			if isFolder {
				wantCalls = 4
			}
			if drv.Calls() != wantCalls {
				t.Fatalf("calls=%d want=%d", drv.Calls(), wantCalls)
			}
		})
	}
}

func TestRefreshStructureChangeFencesReadsStartedDuringRefresh(t *testing.T) {
	drv := newMockCloudDriver("fixture_cloud")
	drv.isDirectory = true
	_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)

	root := storage.RootLocation()
	child := storage.IDLocation("item")
	if _, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{}); err != nil {
		t.Fatal(err)
	}
	drv.SetName("renamed folder")

	refreshGate := drv.ArmPause(nil)
	type listRes struct {
		listing storage.DirectoryListing
		err     error
	}
	refreshCh := make(chan listRes, 1)
	go func() {
		l, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{Mode: ModeRefresh})
		refreshCh <- listRes{l, err}
	}()
	waitChan(t, refreshGate.started, "refresh start")

	childGate := drv.ArmPause(nil)
	childCh := make(chan listRes, 1)
	go func() {
		l, err := svc.ListDirectory(context.Background(), "cloud", child, ListOptions{})
		childCh <- listRes{l, err}
	}()
	waitChan(t, childGate.started, "child read start")

	close(refreshGate.resume)
	latestRes := <-refreshCh
	if latestRes.err != nil {
		t.Fatal(latestRes.err)
	}
	close(childGate.resume)
	if childRes := <-childCh; childRes.err != nil {
		t.Fatal(childRes.err)
	}

	if _, ok := svc.Cache().Get(DirectoryKey{"cloud", 1, child}); ok {
		t.Fatalf("child read started before refresh reconciliation must not populate cache")
	}
	cachedRoot, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
	if err != nil || !reflect.DeepEqual(cachedRoot, latestRes.listing) || latestRes.listing.Items[0].Name != "renamed folder" || drv.Calls() != 3 {
		t.Fatalf("unexpected root state: calls=%d", drv.Calls())
	}

	// Incomplete live chain invalidates entire storage.
	if _, err := svc.ListDirectory(context.Background(), "cloud", child, ListOptions{}); err != nil {
		t.Fatal(err)
	}
	incomplete := storage.CloneDirectoryListing(latestRes.listing)
	incomplete.DirectoryID = nil
	incomplete.Breadcrumbs = nil
	if !svc.Cache().ReconcileRefresh(DirectoryKey{"cloud", 1, root}, incomplete) {
		t.Fatalf("expected incomplete chain to trigger invalidation")
	}
	if _, ok := svc.Cache().Get(DirectoryKey{"cloud", 1, root}); ok {
		t.Fatalf("root should be invalidated")
	}
	if _, ok := svc.Cache().Get(DirectoryKey{"cloud", 1, child}); ok {
		t.Fatalf("child should be invalidated")
	}
}

func TestCapacityEvictsLeastRecentlyUsedListing(t *testing.T) {
	drv := newMockCloudDriver("fixture_cloud")
	cache := NewCache(config.CacheSettings{MaxEntries: 2}, CacheOptions{})
	_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, cache)

	for _, val := range []string{"a", "b", "a", "c", "a", "c"} {
		if _, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation(val), ListOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if drv.Calls() != 3 {
		t.Fatalf("expected 3 calls, got %d", drv.Calls())
	}
	if cache.Ancestor("cloud", 1, "b", false) != nil {
		t.Fatalf("evicted 'b' should be removed from ancestor index")
	}
	if cache.Ancestor("cloud", 1, "a", false) == nil || cache.Ancestor("cloud", 1, "c", false) == nil {
		t.Fatalf("'a' and 'c' should remain indexed")
	}

	if _, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation("b"), ListOptions{}); err != nil {
		t.Fatal(err)
	}
	if drv.Calls() != 4 {
		t.Fatalf("expected 4 calls after 'b' miss, got %d", drv.Calls())
	}
	svc.InvalidateRename("cloud", NewRenameCacheScope("b"))
	if cache.Ancestor("cloud", 1, "b", false) != nil {
		t.Fatalf("'b' ancestor should be invalidated")
	}
	if cache.Ancestor("cloud", 1, "root-id", false) == nil {
		t.Fatalf("root-id ancestor should remain via 'c'")
	}
	cache.InvalidateConnection("cloud")
	if cache.Ancestor("cloud", 1, "root-id", false) != nil {
		t.Fatalf("InvalidateConnection should clear all ancestors")
	}
}

func TestFailedReadsDoNotFillCache(t *testing.T) {
	drv := newMockCloudDriver("fixture_cloud")
	_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)

	drv.SetFail(true)
	_, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{})
	assertFaultCode(t, err, fault.Provider)

	drv.SetFail(false)
	drv.SetName("small")
	for range 2 {
		l, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{})
		if err != nil || l.Items[0].Name != "small" {
			t.Fatalf("unexpected read: %+v %v", l, err)
		}
	}
	if drv.Calls() != 2 {
		t.Fatalf("expected 2 calls, got %d", drv.Calls())
	}
}

func TestPathRequestsResolveAgainAndOnlyPopulateCanonicalIDs(t *testing.T) {
	firstDrv := newMockCloudDriver("fixture_cloud")
	secondDrv := newMockCloudDriver("fixture_other")
	secondDrv.SetName("other account")
	_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": firstDrv, "other": secondDrv}, true, nil)

	pathLoc := storage.PathLocation("folder")
	original, err := svc.ListDirectory(context.Background(), "cloud", pathLoc, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	byID, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation("folder"), ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.ListDirectory(context.Background(), "other", storage.IDLocation("folder"), ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(byID, original) || firstDrv.Calls() != 1 || secondDrv.Calls() != 1 {
		t.Fatalf("canonical ID should hit cache: first=%d second=%d", firstDrv.Calls(), secondDrv.Calls())
	}
	if other.Items[0].Name != "other account" {
		t.Fatalf("unexpected other storage item: %s", other.Items[0].Name)
	}

	firstDrv.SetPathID("replacement-id")
	firstDrv.SetName("replacement")
	remapped, err := svc.ListDirectory(context.Background(), "cloud", pathLoc, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if remapped.Location == nil || *remapped.Location != storage.IDLocation("replacement-id") ||
		remapped.Items[0].Name != "replacement" || firstDrv.Calls() != 2 {
		t.Fatalf("path alias should resolve again: %+v calls=%d", remapped, firstDrv.Calls())
	}
}

func TestProviderWithoutCacheCapabilityReadsLive(t *testing.T) {
	drv := newMockCloudDriver("fixture_direct")
	_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"direct": drv}, false, nil)

	if _, err := svc.ListDirectory(context.Background(), "direct", storage.RootLocation(), ListOptions{}); err != nil {
		t.Fatal(err)
	}
	drv.SetName("changed")
	got, err := svc.ListDirectory(context.Background(), "direct", storage.RootLocation(), ListOptions{})
	if err != nil || got.Items[0].Name != "changed" || drv.Calls() != 2 {
		t.Fatalf("expected live read without cache, calls=%d err=%v", drv.Calls(), err)
	}
}

func TestConcurrentMissesShareReadWithoutRepopulatingAfterInterruption(t *testing.T) {
	interruptions := []string{"refresh", "navigate", "failed_refresh", "write", "invalidate", "invalidate_all"}
	for _, interruption := range interruptions {
		t.Run(interruption, func(t *testing.T) {
			drv := newMockCloudDriver("fixture_cloud")
			mgr, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)
			root := storage.RootLocation()
			key := DirectoryKey{"cloud", 1, root}

			gate := drv.ArmPause(nil)
			type listRes struct {
				listing storage.DirectoryListing
				err     error
			}
			firstCh := make(chan listRes, 1)
			go func() {
				l, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
				firstCh <- listRes{l, err}
			}()
			waitChan(t, gate.started, "first read start")

			secondCh := make(chan listRes, 1)
			go func() {
				l, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
				secondCh <- listRes{l, err}
			}()
			waitForWaiters(t, svc, key, 2)

			if drv.Calls() != 1 {
				t.Fatalf("expected 1 shared call, got %d", drv.Calls())
			}
			drv.SetName("updated")

			switch interruption {
			case "refresh", "navigate":
				mode := ModeRefresh
				if interruption == "navigate" {
					mode = ModeNavigate
				}
				refreshed, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation("root-id"), ListOptions{Mode: mode})
				if err != nil || refreshed.Items[0].Name != "updated" {
					t.Fatalf("live %s failed: %+v %v", interruption, refreshed, err)
				}
			case "failed_refresh":
				drv.SetFail(true)
				_, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{Mode: ModeRefresh})
				assertFaultCode(t, err, fault.Provider)
				drv.SetFail(false)
			case "write":
				guard, err := mgr.AcquireExecution("cloud", 1)
				if err != nil {
					t.Fatal(err)
				}
				err = svc.WithWrite("cloud", 1, NewRenameCacheScope(), func() error {
					_, busyErr := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{Mode: ModeRefresh})
					assertFaultCode(t, busyErr, fault.StorageBusy)
					return nil
				})
				guard.Release()
				if err != nil {
					t.Fatal(err)
				}
			case "invalidate":
				svc.Cache().InvalidateConnection("cloud")
			case "invalidate_all":
				svc.Cache().InvalidateAll()
			}

			close(gate.resume)
			res1 := <-firstCh
			res2 := <-secondCh
			if res1.err != nil || res2.err != nil {
				t.Fatalf("coalesced reads failed: %v / %v", res1.err, res2.err)
			}
			if res1.listing.Items[0].Name != "original" || res2.listing.Items[0].Name != "original" {
				t.Fatalf("expected original for both waiters")
			}
			// Mutate first result and verify second is an independent copy.
			res1.listing.Items[0].Name = "mutated"
			if res2.listing.Items[0].Name != "original" {
				t.Fatalf("coalesced waiters must receive isolated copies")
			}

			after, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{})
			if err != nil || after.Items[0].Name != "updated" {
				t.Fatalf("stale flight repopulated cache: got %+v err=%v", after, err)
			}
			wantCalls := 2
			if interruption == "failed_refresh" {
				wantCalls = 3
			}
			if drv.Calls() != wantCalls {
				t.Fatalf("calls=%d want=%d", drv.Calls(), wantCalls)
			}
		})
	}
}

func TestLateNotFoundDoesNotEvictSuccessfulRefresh(t *testing.T) {
	drv := newMockCloudDriver("fixture_cloud")
	_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)

	gate := drv.ArmPause(&fault.Error{Code: fault.NotFound, Message: "Directory was missing"})
	oldErrCh := make(chan error, 1)
	go func() {
		_, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{})
		oldErrCh <- err
	}()
	waitChan(t, gate.started, "old read start")

	refreshed, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation("root-id"), ListOptions{Mode: ModeRefresh})
	if err != nil {
		t.Fatal(err)
	}

	close(gate.resume)
	assertFaultCode(t, <-oldErrCh, fault.NotFound)

	cached, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{})
	if err != nil || !reflect.DeepEqual(cached, refreshed) || drv.Calls() != 2 {
		t.Fatalf("late NotFound evicted refreshed cache: calls=%d", drv.Calls())
	}
}

func TestRefreshOverlappingWriteCannotConfirmDirectory(t *testing.T) {
	drv := newMockCloudDriver("fixture_cloud")
	mgr, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)

	gate := drv.ArmPause(nil)
	refreshErrCh := make(chan error, 1)
	go func() {
		_, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{Mode: ModeRefresh})
		refreshErrCh <- err
	}()
	waitChan(t, gate.started, "refresh start")

	guard, err := mgr.AcquireExecution("cloud", 1)
	if err != nil {
		t.Fatal(err)
	}
	err = svc.WithWrite("cloud", 1, NewRenameCacheScope(), func() error {
		drv.SetName("updated")
		return nil
	})
	guard.Release()
	if err != nil {
		t.Fatal(err)
	}

	close(gate.resume)
	assertFaultCode(t, <-refreshErrCh, fault.StorageBusy)

	got, err := svc.ListDirectory(context.Background(), "cloud", storage.RootLocation(), ListOptions{})
	if err != nil || got.Items[0].Name != "updated" {
		t.Fatalf("expected updated listing after overlapping refresh rejected, got %+v %v", got, err)
	}
}

func TestNewLiveReadSupersedesOlderReadAcrossStorage(t *testing.T) {
	for _, mode := range []Mode{ModeRefresh, ModeNavigate} {
		for _, sameDir := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s_same=%v", mode, sameDir), func(t *testing.T) {
				drv := newMockCloudDriver("fixture_cloud")
				_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)

				gate := drv.ArmPause(nil)
				firstErrCh := make(chan error, 1)
				go func() {
					_, err := svc.ListDirectory(context.Background(), "cloud", storage.PathLocation("first"), ListOptions{Mode: mode})
					firstErrCh <- err
				}()
				waitChan(t, gate.started, "first live read start")

				if !sameDir {
					drv.SetPathID("other-folder")
				}
				drv.SetName("newer")
				latest, err := svc.ListDirectory(context.Background(), "cloud", storage.PathLocation("second"), ListOptions{Mode: mode})
				if err != nil {
					t.Fatal(err)
				}

				close(gate.resume)
				assertFaultCode(t, <-firstErrCh, fault.StorageBusy)

				if !sameDir {
					if _, ok := svc.Cache().Get(DirectoryKey{"cloud", 1, storage.IDLocation("folder")}); ok {
						t.Fatalf("superseded live read must not publish")
					}
				}
				cached, err := svc.ListDirectory(context.Background(), "cloud", *latest.Location, ListOptions{})
				if err != nil || !reflect.DeepEqual(cached, latest) || drv.Calls() != 2 {
					t.Fatalf("latest live read should stay cached, calls=%d", drv.Calls())
				}
			})
		}
	}
}

func TestHintedNavigationInheritsExpiryAndRetriesOnMetadataConflict(t *testing.T) {
	clock := newFakeClock(100)
	cache := NewCache(config.CacheSettings{TTL: 600, EmptyTTL: 30, MaxEntries: 16}, CacheOptions{Now: clock.Now})
	drv := newMockCloudDriver("fixture_cloud")

	conflictNext := false
	seenHints := 0
	drv.customRead = func(_ context.Context, loc storage.Location, opts storage.DirectoryReadOptions) (storage.DirectoryListing, error) {
		root := storage.RootLocation()
		if loc.Kind == storage.LocationRoot {
			folderLoc := storage.IDLocation("sub")
			return storage.DirectoryListing{
				RootID:      "root-id",
				Provider:    "fixture_cloud",
				Path:        "",
				Location:    &root,
				DirectoryID: strPtr("root-id"),
				Breadcrumbs: []storage.DirectoryBreadcrumb{{Name: "Root", Location: root}},
				Items: []storage.FileItem{{
					ID:             "sub",
					Name:           "Sub",
					Path:           "Sub",
					ParentPath:     "",
					IsDirectory:    true,
					Location:       &folderLoc,
					ParentLocation: &root,
				}},
			}, nil
		}
		if opts.Hint != nil {
			seenHints++
			if conflictNext {
				conflictNext = false
				return storage.DirectoryListing{}, storage.NewDirectoryMetadataConflict("folder moved")
			}
			subLoc := storage.IDLocation("sub")
			return storage.DirectoryListing{
				RootID:         *opts.Hint.RootID,
				Provider:       "fixture_cloud",
				Path:           "Sub",
				ParentPath:     strPtr(""),
				Location:       &subLoc,
				ParentLocation: &opts.Hint.ParentLocation,
				DirectoryID:    strPtr("sub"),
				Breadcrumbs:    opts.Hint.Breadcrumbs(opts.Hint.Folder.Name),
				Items: []storage.FileItem{{
					ID:             "file-1",
					Name:           "doc.txt",
					Path:           "Sub/doc.txt",
					ParentPath:     "Sub",
					ParentLocation: &subLoc,
				}},
			}, nil
		}
		// Unhinted live fallback returns fresh name "SubRenamed".
		subLoc := storage.IDLocation("sub")
		return storage.DirectoryListing{
			RootID:         "root-id",
			Provider:       "fixture_cloud",
			Path:           "SubRenamed",
			ParentPath:     strPtr(""),
			Location:       &subLoc,
			ParentLocation: &root,
			DirectoryID:    strPtr("sub"),
			Breadcrumbs: []storage.DirectoryBreadcrumb{
				{Name: "Root", Location: root},
				{Name: "SubRenamed", Location: subLoc},
			},
			Items: []storage.FileItem{{
				ID:             "file-1",
				Name:           "doc.txt",
				Path:           "SubRenamed/doc.txt",
				ParentPath:     "SubRenamed",
				ParentLocation: &subLoc,
			}},
		}, nil
	}

	_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, cache)
	root := storage.RootLocation()
	sub := storage.IDLocation("sub")

	if _, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{}); err != nil {
		t.Fatal(err)
	}
	rootDeadline, _ := cache.ExpiresAt(DirectoryKey{"cloud", 1, root})

	// Advance 100s, then navigate to "sub" with parent_location=root -> inherits rootDeadline.
	clock.Advance(100 * time.Second)
	listing, err := svc.ListDirectory(context.Background(), "cloud", sub, ListOptions{ParentLocation: &root})
	if err != nil {
		t.Fatal(err)
	}
	if seenHints != 1 || listing.Path != "Sub" {
		t.Fatalf("expected hinted read with path Sub, seenHints=%d path=%s", seenHints, listing.Path)
	}
	subDeadline, ok := cache.ExpiresAt(DirectoryKey{"cloud", 1, sub})
	if !ok || !subDeadline.Equal(rootDeadline) {
		t.Fatalf("hinted listing should inherit parent deadline %v, got %v", rootDeadline, subDeadline)
	}

	// Evict sub only, trigger conflict on hinted read -> must invalidate parent root and retry unhinted with fresh deadline!
	cache.InvalidateDirectory(DirectoryKey{"cloud", 1, sub}, nil)
	// Re-cache root at t=200.
	if _, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(50 * time.Second)
	conflictNext = true
	retried, err := svc.ListDirectory(context.Background(), "cloud", sub, ListOptions{ParentLocation: &root})
	if err != nil {
		t.Fatal(err)
	}
	if retried.Path != "SubRenamed" {
		t.Fatalf("expected unhinted retry result 'SubRenamed', got %q", retried.Path)
	}
	if _, ok := cache.Get(DirectoryKey{"cloud", 1, root}); ok {
		t.Fatalf("stale parent root should have been invalidated on hinted conflict")
	}
	retriedDeadline, ok := cache.ExpiresAt(DirectoryKey{"cloud", 1, sub})
	wantFreshDeadline := clock.Now().Add(600 * time.Second)
	if !ok || !retriedDeadline.Equal(wantFreshDeadline) {
		t.Fatalf("unhinted retry should receive fresh TTL deadline %v, got %v", wantFreshDeadline, retriedDeadline)
	}
}

func TestNavigateReusesAncestorsAndRetriesWhenBorrowedAncestorConflicts(t *testing.T) {
	clock := newFakeClock(100)
	cache := NewCache(config.CacheSettings{TTL: 600, EmptyTTL: 30, MaxEntries: 16}, CacheOptions{Now: clock.Now})
	drv := newMockCloudDriver("fixture_cloud")

	remoteMetaLoads := 0
	conflictBorrowed := false
	drv.customRead = func(ctx context.Context, loc storage.Location, opts storage.DirectoryReadOptions) (storage.DirectoryListing, error) {
		rootMeta := storage.DirectoryMetadata{ID: "root-id", Name: "Root", DriveID: strPtr("d1")}
		parentMeta := storage.DirectoryMetadata{ID: "parent", Name: "Parent", ParentID: strPtr("root-id"), DriveID: strPtr("d1")}
		childMeta := storage.DirectoryMetadata{ID: "child", Name: "Child", ParentID: strPtr("parent"), DriveID: strPtr("d1")}

		if loc == storage.IDLocation("parent") {
			pLoc := storage.IDLocation("parent")
			root := storage.RootLocation()
			return storage.DirectoryListing{
				RootID:         "root-id",
				Provider:       "fixture_cloud",
				Path:           "Parent",
				ParentPath:     strPtr(""),
				Location:       &pLoc,
				ParentLocation: &root,
				DirectoryID:    strPtr("parent"),
				DriveID:        strPtr("d1"),
				Breadcrumbs: []storage.DirectoryBreadcrumb{
					{Name: "Root", Location: root},
					{Name: "Parent", Location: pLoc},
				},
				Items: []storage.FileItem{{ID: "child", Name: "Child", Path: "Parent/Child", ParentPath: "Parent", IsDirectory: true, ParentLocation: &pLoc}},
			}, nil
		}

		if opts.AncestorLookup != nil && conflictBorrowed {
			// Simulate borrowing "parent" then encountering metadata conflict.
			_ = opts.AncestorLookup("parent", false)
			conflictBorrowed = false
			return storage.DirectoryListing{}, storage.NewDirectoryMetadataConflict("borrowed ancestor moved")
		}

		anc, err := storage.ResolveAncestry(ctx, childMeta, rootMeta, func(_ context.Context, id string) (storage.DirectoryMetadata, error) {
			remoteMetaLoads++
			if id == "parent" {
				return parentMeta, nil
			}
			return storage.DirectoryMetadata{}, errors.New("unexpected")
		}, opts.AncestorLookup)
		if err != nil {
			return storage.DirectoryListing{}, err
		}

		cLoc := storage.IDLocation("child")
		pLoc := storage.IDLocation("parent")
		return storage.DirectoryListing{
			RootID:         anc.Chain[0].ID,
			Provider:       "fixture_cloud",
			Path:           "Parent/Child",
			ParentPath:     strPtr("Parent"),
			Location:       &cLoc,
			ParentLocation: &pLoc,
			DirectoryID:    strPtr("child"),
			DriveID:        anc.DriveID,
			Breadcrumbs:    anc.Breadcrumbs(),
			Items:          []storage.FileItem{{ID: "f1", Name: "a.txt", Path: "Parent/Child/a.txt", ParentPath: "Parent/Child", ParentLocation: &cLoc}},
		}, nil
	}

	_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, cache)

	// Populate "parent" at t=100.
	if _, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation("parent"), ListOptions{}); err != nil {
		t.Fatal(err)
	}
	parentDeadline, _ := cache.ExpiresAt(DirectoryKey{"cloud", 1, storage.IDLocation("parent")})

	// At t=150, navigate to "child" -> reuses cached "parent" ancestor with 0 remote parent loads and inherits parentDeadline.
	clock.Advance(50 * time.Second)
	nav, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation("child"), ListOptions{Mode: ModeNavigate})
	if err != nil {
		t.Fatal(err)
	}
	if remoteMetaLoads != 0 || len(nav.Breadcrumbs) != 3 {
		t.Fatalf("expected 0 remote loads and 3 breadcrumbs, got loads=%d crumbs=%d", remoteMetaLoads, len(nav.Breadcrumbs))
	}
	childDeadline, _ := cache.ExpiresAt(DirectoryKey{"cloud", 1, storage.IDLocation("child")})
	if !childDeadline.Equal(parentDeadline) {
		t.Fatalf("navigate should cap expiry at borrowed ancestor deadline %v, got %v", parentDeadline, childDeadline)
	}

	// Now navigate when borrowed ancestor conflicts -> invalidates borrowed "parent" and retries without AncestorLookup!
	clock.Advance(50 * time.Second)
	conflictBorrowed = true
	if _, err := svc.ListDirectory(context.Background(), "cloud", storage.IDLocation("child"), ListOptions{Mode: ModeNavigate}); err != nil {
		t.Fatal(err)
	}
	if remoteMetaLoads != 1 {
		t.Fatalf("expected 1 remote parent load on unhinted retry, got %d", remoteMetaLoads)
	}
	if _, ok := cache.Get(DirectoryKey{"cloud", 1, storage.IDLocation("parent")}); ok {
		t.Fatalf("conflicting borrowed ancestor 'parent' should be invalidated")
	}
}

func TestWithWriteInvalidatesOnErrorAndPanic(t *testing.T) {
	drv := newMockCloudDriver("fixture_cloud")
	_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, nil)
	root := storage.RootLocation()

	if _, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{}); err != nil {
		t.Fatal(err)
	}
	wantErr := errors.New("write interrupted")
	err := svc.WithWrite("cloud", 1, NewRenameCacheScope(), func() error {
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("got err=%v, want %v", err, wantErr)
	}
	if _, ok := svc.Cache().Get(DirectoryKey{"cloud", 1, root}); ok {
		t.Fatalf("cache should be invalidated after error in WithWrite")
	}

	// Re-populate and test panic cleanup.
	if _, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{}); err != nil {
		t.Fatal(err)
	}
	panicked := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		_ = svc.WithWrite("cloud", 1, NewRenameCacheScope(), func() error {
			panic("boom")
		})
	}()
	if !panicked {
		t.Fatalf("expected panic to propagate")
	}
	if _, ok := svc.Cache().Get(DirectoryKey{"cloud", 1, root}); ok {
		t.Fatalf("cache should be invalidated after panic in WithWrite")
	}
	// Ensure writing flag was cleaned up so cached reads work again.
	if _, err := svc.ListDirectory(context.Background(), "cloud", root, ListOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.Cache().Get(DirectoryKey{"cloud", 1, root}); !ok {
		t.Fatalf("expected cache to repopulate cleanly after panic recovery")
	}
}

func TestConcurrentReadsInvalidationsAndWritesRace(t *testing.T) {
	drv := newMockCloudDriver("fixture_cloud")
	_, svc := storageServicesFor(t, map[string]*mockCloudDriver{"cloud": drv}, true, NewCache(config.CacheSettings{MaxEntries: 4}, CacheOptions{}))

	var wg sync.WaitGroup
	locations := []storage.Location{
		storage.RootLocation(),
		storage.IDLocation("root-id"),
		storage.IDLocation("a"),
		storage.IDLocation("b"),
		storage.IDLocation("c"),
	}

	for g := range 12 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 40 {
				loc := locations[(id+i)%len(locations)]
				switch (id + i) % 5 {
				case 0:
					ctx, cancel := context.WithCancel(context.Background())
					if i%3 == 0 {
						cancel()
					}
					_, _ = svc.ListDirectory(ctx, "cloud", loc, ListOptions{Mode: ModeCached})
					cancel()
				case 1:
					_, _ = svc.ListDirectory(context.Background(), "cloud", loc, ListOptions{Mode: ModeRefresh})
				case 2:
					_, _ = svc.ListDirectory(context.Background(), "cloud", loc, ListOptions{Mode: ModeNavigate})
				case 3:
					_, _ = svc.ListDirectory(context.Background(), "cloud", loc, ListOptions{Mode: ModeVerify})
				case 4:
					if i%2 == 0 {
						svc.Cache().InvalidateConnection("cloud")
					} else {
						scope := NewRenameCacheScope("a")
						_ = svc.WithWrite("cloud", 1, scope, func() error {
							scope.ObserveFile("item", storage.RootLocation(), "original", storage.RenameFile{
								ID:             "item",
								Name:           "renamed",
								ParentLocation: locPtr(storage.RootLocation()),
							}, true)
							return nil
						})
					}
				}
			}
		}(g)
	}
	wg.Wait()

	if activeFlightCount(svc) != 0 {
		t.Fatalf("expected 0 leaked flights after concurrency stress, got %d", activeFlightCount(svc))
	}
}
