package storage_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type spyCache struct {
	mu          sync.Mutex
	invalidated []string
	allCount    int
}

func (c *spyCache) InvalidateRenameResources(string, map[storage.RenameResource]struct{}) {}

func (c *spyCache) InvalidateConnection(storageID string) {
	c.mu.Lock()
	c.invalidated = append(c.invalidated, storageID)
	c.mu.Unlock()
}

func (c *spyCache) InvalidateAll() {
	c.mu.Lock()
	c.allCount++
	c.mu.Unlock()
}

type hookRepo struct {
	base   storage.Repository
	mu     sync.Mutex
	onSave func(state storage.State) error
	saves  int
}

func (r *hookRepo) Load() (*storage.State, error) {
	return r.base.Load()
}

func (r *hookRepo) Save(state storage.State) error {
	r.mu.Lock()
	r.saves++
	hook := r.onSave
	r.mu.Unlock()
	if hook != nil {
		if err := hook(state); err != nil {
			return err
		}
	}
	return r.base.Save(state)
}

func (r *hookRepo) setOnSave(fn func(state storage.State) error) {
	r.mu.Lock()
	r.onSave = fn
	r.mu.Unlock()
}

type fakeDriver struct {
	storage.Driver
	providerType string
	closed       atomic.Int32
	onClose      func()
}

func (d *fakeDriver) ProviderType() string { return d.providerType }
func (d *fakeDriver) Close() error {
	d.closed.Add(1)
	if d.onClose != nil {
		d.onClose()
	}
	return nil
}

type fakeAuth struct {
	mu      sync.Mutex
	record  storage.Record
	persist storage.AuthPersistFunc
	guard   storage.AuthGuardFunc
	state   string
	onStart func(redirectURI string) (storage.AuthorizationStart, error)
	onEnd   func(ctx context.Context, code, state string, persist storage.AuthPersistFunc, guard storage.AuthGuardFunc) error
}

func (a *fakeAuth) Status() storage.AuthorizationStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, hasClient := a.record.Config["client_id"]
	configured := hasClient && a.record.Config["client_id"] != nil
	connected := a.record.Credentials["refresh_token"] != ""
	var accID *string
	if v, ok := a.record.Credentials["account_id"]; ok {
		accID = &v
	}
	return storage.AuthorizationStatus{
		Configured: configured,
		Connected:  connected,
		AccountID:  accID,
	}
}

func (a *fakeAuth) Disconnect() error {
	if err := a.guard(); err != nil {
		return err
	}
	creds := map[string]string{}
	if secret, ok := a.record.Credentials["client_secret"]; ok {
		creds["client_secret"] = secret
	}
	if err := a.persist(a.record.Config, creds, storage.AuthPersistOptions{RequireMutable: true}); err != nil {
		return err
	}
	a.mu.Lock()
	a.record.Credentials = creds
	a.mu.Unlock()
	return nil
}

func (a *fakeAuth) StartAuthorization(redirectURI string) (storage.AuthorizationStart, error) {
	if err := a.guard(); err != nil {
		return storage.AuthorizationStart{}, err
	}
	if a.onStart != nil {
		return a.onStart(redirectURI)
	}
	a.mu.Lock()
	a.state = fmt.Sprintf("state-%d", time.Now().UnixNano())
	st := a.state
	a.mu.Unlock()
	return storage.AuthorizationStart{
		AuthorizationURL: "https://auth.example.test/?state=" + st,
		State:            st,
	}, nil
}

func (a *fakeAuth) FinishAuthorization(ctx context.Context, code, state string) error {
	if a.onEnd != nil {
		return a.onEnd(ctx, code, state, a.persist, a.guard)
	}
	if err := a.guard(); err != nil {
		return err
	}
	creds := storage.CloneCredentials(a.record.Credentials)
	creds["refresh_token"] = "tok-" + code
	creds["account_id"] = "acc-" + code
	return a.persist(a.record.Config, creds, storage.AuthPersistOptions{RequireMutable: true})
}

func (a *fakeAuth) AccessToken(_ context.Context, _ bool) (string, error) {
	return "access", nil
}

func makeTestManager(t *testing.T, localRoot string, stateFile string, opts storage.ManagerOptions) (*storage.Manager, *hookRepo, *spyCache) {
	t.Helper()
	reg, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}
	cache := &spyCache{}
	if opts.CacheInvalidator == nil {
		opts.CacheInvalidator = cache
	}
	repo := &hookRepo{base: statefile.New(stateFile, nil)}
	mgr, err := storage.Bootstrap(reg, repo, localRoot, opts)
	if err != nil {
		t.Fatal(err)
	}
	return mgr, repo, cache
}

func strPtr(s string) *string { return &s }

func TestBootstrapCreatesDefaultLocalAndRestoresExistingState(t *testing.T) {
	tmp := t.TempDir()
	localRoot := filepath.Join(tmp, "files")
	stateFile := filepath.Join(tmp, "storages.json")

	mgr, _, _ := makeTestManager(t, localRoot, stateFile, storage.ManagerOptions{})
	snap := mgr.StateSnapshot()
	if !reflect.DeepEqual(snap.ConnectionOrder, []string{"default-local"}) {
		t.Fatalf("unexpected connections: %v", snap.ConnectionOrder)
	}
	rec, err := mgr.Record("default-local")
	if err != nil {
		t.Fatal(err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(localRoot)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Name != "Local Files" || rec.Revision != 1 || rec.Config["root_path"] != resolvedRoot {
		t.Fatalf("unexpected default-local record: %+v", rec)
	}
	if !storage.EqualPreferences(snap.Preferences, storage.DefaultPreferences()) {
		t.Fatalf("unexpected default preferences: %+v", snap.Preferences)
	}

	// Reloading with an alternate default root restores saved state without creating the alternate dir.
	altRoot := filepath.Join(tmp, "different-default")
	restored, _, _ := makeTestManager(t, altRoot, stateFile, storage.ManagerOptions{})
	if !reflect.DeepEqual(restored.StateSnapshot(), snap) {
		t.Fatalf("restored state mismatch")
	}
	if _, err := os.Stat(altRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("alternate root should not be created when state file exists")
	}
}

func TestBootstrapRejectsCorruptStateWithoutOverwriting(t *testing.T) {
	for _, payload := range []string{
		`{"schema_version":3}`,
		`{"schema_version":3,"connections":{}}`,
		`{"schema_version":3,"connections":{"default-local":{"storage_id":"default-local","provider_type":"onedrive","name":"Bad","config":{}}}}`,
	} {
		tmp := t.TempDir()
		stateFile := filepath.Join(tmp, "storages.json")
		if err := os.WriteFile(stateFile, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		reg, err := provider.Registry()
		if err != nil {
			t.Fatal(err)
		}
		_, err = storage.Bootstrap(reg, statefile.New(stateFile, nil), filepath.Join(tmp, "files"), storage.ManagerOptions{})
		var fe *fault.Error
		if !errors.As(err, &fe) || fe.Code != fault.Provider {
			t.Fatalf("payload %s: expected PROVIDER_ERROR, got %v", payload, err)
		}
		raw, _ := os.ReadFile(stateFile)
		if string(raw) != payload {
			t.Fatalf("corrupt state file was modified")
		}
	}
}

func TestConnectionLifecycleSecretsAndUnchangedUpdate(t *testing.T) {
	tmp := t.TempDir()
	stateFile := filepath.Join(tmp, "storages.json")
	mgr, repo, cache := makeTestManager(t, filepath.Join(tmp, "files"), stateFile, storage.ManagerOptions{})

	// OneDrive does not accept client_secret; Google Drive does.
	if _, err := mgr.Create(storage.CreateRequest{
		ProviderType: "onedrive", Name: "OD", Config: map[string]any{}, ClientSecret: strPtr("secret"),
	}); err == nil {
		t.Fatal("expected onedrive to reject client_secret")
	}
	gd, err := mgr.Create(storage.CreateRequest{
		ProviderType: "google_drive", Name: "GD", Config: map[string]any{"client_id": "  id-1  "}, ClientSecret: strPtr("sec-1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !gd.HasClientSecret || gd.Config["client_id"] != "id-1" {
		t.Fatalf("unexpected google_drive info: %+v", gd)
	}
	if _, hasSecretInConfig := gd.Config["client_secret"]; hasSecretInConfig {
		t.Fatalf("secret leaked into config")
	}

	// Simulate account connection and cloud default.
	if err := mgr.PersistAuth(gd.StorageID, map[string]any{"client_id": "id-1"}, map[string]string{
		"client_secret": "sec-1",
		"account_id":    "acc-a",
		"refresh_token": "ref-1",
	}, storage.AuthPersistOptions{RequireMutable: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.UpdateAppSettings(storage.AppSettingsPatch{
		CloudDefaultLocsSet: true,
		CloudDefaultLocations: map[string]*storage.CloudDefaultLocation{
			gd.StorageID: {AccountID: "acc-a", Location: storage.IDLocation("folder-a")},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Unchanged updates must NOT call repo.Save.
	repo.setOnSave(func(storage.State) error {
		return &fault.Error{Code: fault.Provider, Message: "must not save"}
	})
	for _, req := range []storage.UpdateRequest{
		{},
		{Name: strPtr("GD")},
		{Config: map[string]any{"client_id": "  id-1  "}},
		{ClientSecret: strPtr("sec-1")},
	} {
		if _, err := mgr.Update(gd.StorageID, req); err != nil {
			t.Fatalf("unchanged update failed: %+v -> %v", req, err)
		}
	}
	repo.setOnSave(nil)

	// Name-only update preserves revision, credentials, and cloud default.
	beforeRec, _ := mgr.Record(gd.StorageID)
	renamed, err := mgr.Update(gd.StorageID, storage.UpdateRequest{Name: strPtr("GD Renamed")})
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Revision != beforeRec.Revision || renamed.Name != "GD Renamed" {
		t.Fatalf("name-only update changed revision: %+v vs %+v", renamed, beforeRec)
	}
	afterNameRec, _ := mgr.Record(gd.StorageID)
	if afterNameRec.Credentials["refresh_token"] != "ref-1" {
		t.Fatalf("name-only update cleared credentials")
	}

	// Config change bumps revision, keeps client_secret, clears tokens and cloud default, invalidates cache.
	updated, err := mgr.Update(gd.StorageID, storage.UpdateRequest{Config: map[string]any{"client_id": "id-2"}})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != beforeRec.Revision+1 || !updated.HasClientSecret || updated.AccountID != nil {
		t.Fatalf("unexpected info after config change: %+v", updated)
	}
	afterCfgRec, _ := mgr.Record(gd.StorageID)
	if !reflect.DeepEqual(afterCfgRec.Credentials, map[string]string{"client_secret": "sec-1"}) {
		t.Fatalf("expected only client_secret to survive config change, got %#v", afterCfgRec.Credentials)
	}
	if _, exists := mgr.AppSettings().Preferences.CloudDefaultLocations[gd.StorageID]; exists {
		t.Fatalf("expected cloud default to be pruned on config change")
	}
	if len(cache.invalidated) == 0 || cache.invalidated[len(cache.invalidated)-1] != gd.StorageID {
		t.Fatalf("expected cache invalidation for %s", gd.StorageID)
	}

	// Cannot delete default-local.
	err = mgr.Delete(storage.DefaultConnectionID)
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.Validation || fe.Details["reason"] != "DEFAULT_CONNECTION_DELETE_FORBIDDEN" {
		t.Fatalf("expected DEFAULT_CONNECTION_DELETE_FORBIDDEN, got %v", err)
	}

	// Can delete non-default connection.
	if err := mgr.Delete(gd.StorageID); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Info(gd.StorageID); err == nil {
		t.Fatal("deleted connection still exists")
	}
}

func TestAppSettingsAccountIsolationAndFailedSave(t *testing.T) {
	tmp := t.TempDir()
	stateFile := filepath.Join(tmp, "storages.json")
	mgr, repo, _ := makeTestManager(t, filepath.Join(tmp, "files"), stateFile, storage.ManagerOptions{})

	cloud, err := mgr.Create(storage.CreateRequest{
		ProviderType: "onedrive", Name: "Cloud", Config: map[string]any{"client_id": "app"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.PersistAuth(cloud.StorageID, map[string]any{"client_id": "app"}, map[string]string{
		"account_id": "acc-a", "refresh_token": "tok-1",
	}, storage.AuthPersistOptions{RequireMutable: true}); err != nil {
		t.Fatal(err)
	}
	revAfterConnect, _ := mgr.Revision(cloud.StorageID)

	// Set default directory for acc-a.
	if _, err := mgr.UpdateAppSettings(storage.AppSettingsPatch{
		ThemeSet:            true,
		Theme:               "dark",
		CloudDefaultLocsSet: true,
		CloudDefaultLocations: map[string]*storage.CloudDefaultLocation{
			cloud.StorageID: {AccountID: "acc-a", Location: storage.IDLocation("folder-a")},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Same-account refresh token rotation keeps revision AND cloud default.
	if err := mgr.PersistAuth(cloud.StorageID, map[string]any{"client_id": "app"}, map[string]string{
		"account_id": "acc-a", "refresh_token": "tok-2",
	}, storage.AuthPersistOptions{RequireMutable: false}); err != nil {
		t.Fatal(err)
	}
	if rev, _ := mgr.Revision(cloud.StorageID); rev != revAfterConnect {
		t.Fatalf("refresh token rotation changed revision: %d -> %d", revAfterConnect, rev)
	}
	if mgr.AppSettings().Preferences.CloudDefaultLocations[cloud.StorageID].Location.Value != "folder-a" {
		t.Fatalf("refresh token rotation lost cloud default")
	}

	// Switching to acc-b bumps revision and clears acc-a's default.
	if err := mgr.PersistAuth(cloud.StorageID, map[string]any{"client_id": "app"}, map[string]string{
		"account_id": "acc-b", "refresh_token": "tok-3",
	}, storage.AuthPersistOptions{RequireMutable: true}); err != nil {
		t.Fatal(err)
	}
	if rev, _ := mgr.Revision(cloud.StorageID); rev != revAfterConnect+1 {
		t.Fatalf("account switch should bump revision")
	}
	if _, exists := mgr.AppSettings().Preferences.CloudDefaultLocations[cloud.StorageID]; exists {
		t.Fatalf("account switch should prune old default location")
	}

	// Saving default with stale account_id fails with STORAGE_CONNECTION_CHANGED.
	_, err = mgr.UpdateAppSettings(storage.AppSettingsPatch{
		CloudDefaultLocsSet: true,
		CloudDefaultLocations: map[string]*storage.CloudDefaultLocation{
			cloud.StorageID: {AccountID: "acc-a", Location: storage.RootLocation()},
		},
	})
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
		t.Fatalf("expected STORAGE_CONNECTION_CHANGED, got %v", err)
	}

	// Saving unsupported location kind (path on onedrive) fails with VALIDATION_ERROR.
	_, err = mgr.UpdateAppSettings(storage.AppSettingsPatch{
		CloudDefaultLocsSet: true,
		CloudDefaultLocations: map[string]*storage.CloudDefaultLocation{
			cloud.StorageID: {AccountID: "acc-b", Location: storage.PathLocation("sub")},
		},
	})
	if !errors.As(err, &fe) || fe.Code != fault.Validation {
		t.Fatalf("expected VALIDATION_ERROR for unsupported location kind, got %v", err)
	}

	// Failed save keeps previous memory state and disk bytes.
	before := mgr.StateSnapshot()
	diskBefore, _ := os.ReadFile(stateFile)
	repo.setOnSave(func(storage.State) error {
		return &fault.Error{Code: fault.Provider, Message: "disk full"}
	})
	// No-op patch succeeds without saving.
	if _, err := mgr.UpdateAppSettings(storage.AppSettingsPatch{ThemeSet: true, Theme: "dark"}); err != nil {
		t.Fatalf("no-op patch should not save: %v", err)
	}
	if _, err := mgr.UpdateAppSettings(storage.AppSettingsPatch{ThemeSet: true, Theme: "light"}); err == nil {
		t.Fatal("expected save failure")
	}
	if !reflect.DeepEqual(mgr.StateSnapshot(), before) {
		t.Fatal("memory state changed after failed save")
	}
	diskAfter, _ := os.ReadFile(stateFile)
	if string(diskAfter) != string(diskBefore) {
		t.Fatal("disk state changed after failed save")
	}
}

func TestDuplicateAccountBindingRejectedWithinSameProvider(t *testing.T) {
	tmp := t.TempDir()
	mgr, _, _ := makeTestManager(t, filepath.Join(tmp, "files"), filepath.Join(tmp, "storages.json"), storage.ManagerOptions{})

	first, _ := mgr.Create(storage.CreateRequest{ProviderType: "onedrive", Name: "First", Config: map[string]any{"client_id": "a"}})
	second, _ := mgr.Create(storage.CreateRequest{ProviderType: "onedrive", Name: "Second", Config: map[string]any{"client_id": "b"}})
	otherProvider, _ := mgr.Create(storage.CreateRequest{ProviderType: "google_drive", Name: "GD", Config: map[string]any{"client_id": "c"}})

	if err := mgr.PersistAuth(first.StorageID, map[string]any{"client_id": "a"}, map[string]string{
		"account_id": "shared-acc", "refresh_token": "tok-1",
	}, storage.AuthPersistOptions{RequireMutable: true}); err != nil {
		t.Fatal(err)
	}
	err := mgr.PersistAuth(second.StorageID, map[string]any{"client_id": "b"}, map[string]string{
		"account_id": "shared-acc", "refresh_token": "tok-2",
	}, storage.AuthPersistOptions{RequireMutable: true})
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.AccountAlreadyConnected ||
		fe.Details["storage_id"] != first.StorageID || fe.Details["storage_name"] != "First" {
		t.Fatalf("expected STORAGE_ACCOUNT_ALREADY_CONNECTED, got %v", err)
	}
	// Same account_id on a different provider is allowed.
	if err := mgr.PersistAuth(otherProvider.StorageID, map[string]any{"client_id": "c"}, map[string]string{
		"account_id": "shared-acc", "refresh_token": "tok-3",
	}, storage.AuthPersistOptions{RequireMutable: true}); err != nil {
		t.Fatalf("same account on different provider should be allowed: %v", err)
	}
}

func TestResetClearsStateSessionsAndCallsHook(t *testing.T) {
	tmp := t.TempDir()
	defaultRoot := filepath.Join(tmp, "files")
	altDir := filepath.Join(tmp, "alt")
	if err := os.MkdirAll(altDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(tmp, "storages.json")

	resetHookCalled := 0
	mgr, _, cache := makeTestManager(t, defaultRoot, stateFile, storage.ManagerOptions{
		OnReset: func() { resetHookCalled++ },
	})
	if _, err := mgr.Update(storage.DefaultConnectionID, storage.UpdateRequest{
		Name: strPtr("Edited"), Config: map[string]any{"root_path": altDir},
	}); err != nil {
		t.Fatal(err)
	}
	extra, err := mgr.Create(storage.CreateRequest{
		ProviderType: "onedrive", Name: "Cloud", Config: map[string]any{"client_id": "app"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.UpdateAppSettings(storage.AppSettingsPatch{LanguageSet: true, Language: "en-US"}); err != nil {
		t.Fatal(err)
	}
	prevRev, _ := mgr.Revision(storage.DefaultConnectionID)

	// Busy connection blocks reset.
	guard, err := mgr.AcquireExecution(storage.DefaultConnectionID, prevRev)
	if err != nil {
		t.Fatal(err)
	}
	_, err = mgr.Reset()
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.StorageBusy {
		t.Fatalf("expected STORAGE_BUSY on reset, got %v", err)
	}
	guard.Release()

	res, err := mgr.Reset()
	if err != nil {
		t.Fatal(err)
	}
	if !storage.EqualPreferences(res.Preferences, storage.DefaultPreferences()) {
		t.Fatalf("preferences not reset: %+v", res.Preferences)
	}
	if resetHookCalled != 1 || cache.allCount != 1 {
		t.Fatalf("expected reset hook and cache.InvalidateAll, got hook=%d cache=%d", resetHookCalled, cache.allCount)
	}
	conns := mgr.ListConnections()
	if len(conns) != 1 || conns[0].StorageID != storage.DefaultConnectionID || conns[0].Name != "Local Files" || conns[0].Revision != prevRev+1 {
		t.Fatalf("unexpected connections after reset: %+v", conns)
	}
	if _, err := mgr.Info(extra.StorageID); err == nil {
		t.Fatal("extra connection survived reset")
	}
}

func TestConcurrencyExecutionGuardExclusivityAndIdempotentRelease(t *testing.T) {
	tmp := t.TempDir()
	mgr, _, _ := makeTestManager(t, filepath.Join(tmp, "files"), filepath.Join(tmp, "storages.json"), storage.ManagerOptions{})

	const workers = 24
	start := make(chan struct{})
	var acquired atomic.Int32
	var busyErrs atomic.Int32
	var holder *storage.ExecutionGuard
	var holderMu sync.Mutex

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			<-start
			g, err := mgr.AcquireExecution(storage.DefaultConnectionID, 1)
			if err == nil {
				acquired.Add(1)
				holderMu.Lock()
				holder = g
				holderMu.Unlock()
				return
			}
			var fe *fault.Error
			if errors.As(err, &fe) && fe.Code == fault.StorageBusy {
				busyErrs.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if acquired.Load() != 1 || busyErrs.Load() != workers-1 {
		t.Fatalf("expected 1 acquired and %d busy, got acquired=%d busy=%d", workers-1, acquired.Load(), busyErrs.Load())
	}
	// Release once, acquire a second guard, then call old guard.Release() again:
	// the second guard must remain held.
	holder.Release()
	second, err := mgr.AcquireExecution(storage.DefaultConnectionID, 1)
	if err != nil {
		t.Fatalf("second acquire failed: %v", err)
	}
	holder.Release()
	if !mgr.IsBusy(storage.DefaultConnectionID) {
		t.Fatal("duplicate Release cleared another holder's busy guard")
	}
	second.Release()
	if mgr.IsBusy(storage.DefaultConnectionID) {
		t.Fatal("busy flag not cleared after release")
	}
}

func TestConcurrencyUpdateCommitSerializesWithAcquireExecution(t *testing.T) {
	tmp := t.TempDir()
	altDir := filepath.Join(tmp, "alt")
	if err := os.MkdirAll(altDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mgr, repo, _ := makeTestManager(t, filepath.Join(tmp, "files"), filepath.Join(tmp, "storages.json"), storage.ManagerOptions{})
	other, err := mgr.Create(storage.CreateRequest{ProviderType: "onedrive", Name: "Other", Config: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}

	saveEntered := make(chan struct{})
	releaseSave := make(chan struct{})
	repo.setOnSave(func(storage.State) error {
		close(saveEntered)
		<-releaseSave
		return nil
	})

	updateErr := make(chan error, 1)
	go func() {
		_, err := mgr.Update(storage.DefaultConnectionID, storage.UpdateRequest{Config: map[string]any{"root_path": altDir}})
		updateErr <- err
	}()
	<-saveEntered

	// While default-local is mid-Save, acquiring execution on an unrelated connection must not block.
	otherGuard, err := mgr.AcquireExecution(other.StorageID, other.Revision)
	if err != nil {
		t.Fatalf("unrelated connection blocked during save: %v", err)
	}
	otherGuard.Release()

	// Acquiring execution on default-local with old revision must wait for Save, then see STORAGE_CONNECTION_CHANGED.
	execResult := make(chan error, 1)
	go func() {
		g, err := mgr.AcquireExecution(storage.DefaultConnectionID, 1)
		if g != nil {
			g.Release()
		}
		execResult <- err
	}()

	select {
	case err := <-execResult:
		t.Fatalf("AcquireExecution returned before Save completed: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	close(releaseSave)
	if err := <-updateErr; err != nil {
		t.Fatalf("update failed: %v", err)
	}
	err = <-execResult
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
		t.Fatalf("expected STORAGE_CONNECTION_CHANGED after commit, got %v", err)
	}
}

func TestConcurrencyParallelMutationsDoNotLoseUpdates(t *testing.T) {
	tmp := t.TempDir()
	stateFile := filepath.Join(tmp, "storages.json")
	mgr, _, _ := makeTestManager(t, filepath.Join(tmp, "files"), stateFile, storage.ManagerOptions{})

	const creates = 12
	var wg sync.WaitGroup
	wg.Add(creates + 10)
	for i := range creates {
		go func(i int) {
			defer wg.Done()
			if _, err := mgr.Create(storage.CreateRequest{
				ProviderType: "onedrive",
				Name:         fmt.Sprintf("Conn-%d", i),
				Config:       map[string]any{"client_id": fmt.Sprintf("id-%d", i)},
			}); err != nil {
				t.Errorf("create %d failed: %v", i, err)
			}
		}(i)
	}
	for i := range 10 {
		go func(i int) {
			defer wg.Done()
			theme := "dark"
			if i%2 == 0 {
				theme = "light"
			}
			if _, err := mgr.UpdateAppSettings(storage.AppSettingsPatch{
				ThemeSet: true, Theme: theme,
			}); err != nil {
				t.Errorf("patch %d failed: %v", i, err)
			}
			_ = mgr.ListConnections()
		}(i)
	}
	wg.Wait()

	// 1 default-local + 12 created connections must all exist both in memory and on disk.
	if got := len(mgr.ListConnections()); got != 1+creates {
		t.Fatalf("expected %d connections, got %d", 1+creates, got)
	}
	reloaded, err := statefile.New(stateFile, nil).Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reloaded.Connections, mgr.StateSnapshot().Connections) ||
		!storage.EqualPreferences(reloaded.Preferences, mgr.AppSettings().Preferences) {
		t.Fatalf("disk state diverged from memory state under concurrent mutations")
	}
}

func TestDriverLeaseDefersCloseUntilReleasedAndWaitsOnManagerClose(t *testing.T) {
	tmp := t.TempDir()
	reg, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}

	var driversMu sync.Mutex
	var created []*fakeDriver
	if err := reg.Register(storage.ProviderDefinition{
		Info: storage.ProviderInfo{
			ProviderType: "mock_cloud",
			Locations:    []string{"root", "id"},
			CanRename:    true,
		},
		DriverFactory: func(_ storage.Record, _ storage.AuthService) (storage.Driver, error) {
			d := &fakeDriver{providerType: "mock_cloud"}
			driversMu.Lock()
			created = append(created, d)
			driversMu.Unlock()
			return d, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	repo := statefile.New(filepath.Join(tmp, "storages.json"), nil)
	mgr, err := storage.Bootstrap(reg, repo, filepath.Join(tmp, "files"), storage.ManagerOptions{})
	if err != nil {
		t.Fatal(err)
	}

	conn, err := mgr.Create(storage.CreateRequest{
		ProviderType: "mock_cloud", Name: "Mock", Config: map[string]any{"v": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	lease1, err := mgr.AcquireDriver(conn.StorageID)
	if err != nil {
		t.Fatal(err)
	}
	lease2, err := mgr.AcquireDriver(conn.StorageID)
	if err != nil {
		t.Fatal(err)
	}
	if lease1.Driver() != lease2.Driver() {
		t.Fatal("expected cached driver to be reused for same revision")
	}
	firstDriver := created[0]

	// Update config while lease1 and lease2 are still held.
	if _, err := mgr.Update(conn.StorageID, storage.UpdateRequest{Config: map[string]any{"v": "2"}}); err != nil {
		t.Fatal(err)
	}
	if firstDriver.closed.Load() != 0 {
		t.Fatal("driver closed while leases were still held")
	}
	lease1.Release()
	if firstDriver.closed.Load() != 0 {
		t.Fatal("driver closed while second lease was still held")
	}
	lease2.Release()
	if firstDriver.closed.Load() != 1 {
		t.Fatalf("expected retired driver to close after last lease released, got %d", firstDriver.closed.Load())
	}

	// Acquire driver on rev 2, call Manager.Close concurrently, and verify Close waits until lease releases.
	lease3, err := mgr.AcquireDriver(conn.StorageID)
	if err != nil {
		t.Fatal(err)
	}
	closeDone := make(chan error, 1)
	go func() {
		closeDone <- mgr.Close(context.Background())
	}()
	select {
	case err := <-closeDone:
		t.Fatalf("Manager.Close returned before active lease released: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	lease3.Release()
	if err := <-closeDone; err != nil {
		t.Fatalf("Manager.Close failed: %v", err)
	}
	if created[1].closed.Load() != 1 {
		t.Fatalf("expected second driver to close cleanly")
	}
}

func TestOAuthConcurrencyStaleConfigBusyAndInFlightRefresh(t *testing.T) {
	tmp := t.TempDir()
	reg, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}

	var currentNow atomic.Pointer[time.Time]
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	currentNow.Store(&t0)

	var lastAuthMu sync.Mutex
	var lastAuth *fakeAuth
	if err := reg.Register(storage.ProviderDefinition{
		Info: storage.ProviderInfo{
			ProviderType: "mock_oauth",
			Locations:    []string{"root", "id"},
			BrowserAuth:  true,
			CanRename:    true,
		},
		CacheDirectories: true,
		AuthFactory: func(record storage.Record, persist storage.AuthPersistFunc, guard storage.AuthGuardFunc) (storage.AuthService, error) {
			a := &fakeAuth{record: record, persist: persist, guard: guard}
			lastAuthMu.Lock()
			lastAuth = a
			lastAuthMu.Unlock()
			return a, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	mgr, _, _ := func() (*storage.Manager, *hookRepo, *spyCache) {
		repo := &hookRepo{base: statefile.New(filepath.Join(tmp, "storages.json"), nil)}
		cache := &spyCache{}
		m, err := storage.Bootstrap(reg, repo, filepath.Join(tmp, "files"), storage.ManagerOptions{
			CacheInvalidator: cache,
			Now:              func() time.Time { return *currentNow.Load() },
		})
		if err != nil {
			t.Fatal(err)
		}
		return m, repo, cache
	}()

	conn, err := mgr.Create(storage.CreateRequest{
		ProviderType: "mock_oauth", Name: "OAuth", Config: map[string]any{"client_id": "app-1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Case 1: OAuth callback mid-flight when config changes must be rejected with STORAGE_CONNECTION_CHANGED.
	startRes, err := mgr.StartAuthorization(conn.StorageID, "http://localhost/cb")
	if err != nil {
		t.Fatal(err)
	}
	inCallback := make(chan struct{})
	releaseCallback := make(chan struct{})
	lastAuthMu.Lock()
	authObj := lastAuth
	lastAuthMu.Unlock()
	authObj.onEnd = func(_ context.Context, code, _ string, persist storage.AuthPersistFunc, _ storage.AuthGuardFunc) error {
		close(inCallback)
		<-releaseCallback
		return persist(map[string]any{"client_id": "app-1"}, map[string]string{
			"account_id": "acc-old", "refresh_token": "tok-" + code,
		}, storage.AuthPersistOptions{RequireMutable: true})
	}

	cbErr := make(chan error, 1)
	go func() {
		_, err := mgr.FinishAuthorization(context.Background(), "code-1", startRes.State, "")
		cbErr <- err
	}()
	<-inCallback
	if _, err := mgr.Update(conn.StorageID, storage.UpdateRequest{Config: map[string]any{"client_id": "app-2"}}); err != nil {
		t.Fatal(err)
	}
	close(releaseCallback)
	var fe *fault.Error
	if err := <-cbErr; !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
		t.Fatalf("expected stale OAuth callback to fail with STORAGE_CONNECTION_CHANGED, got %v", err)
	}
	rec, _ := mgr.Record(conn.StorageID)
	if rec.Config["client_id"] != "app-2" || len(rec.Credentials) != 0 {
		t.Fatalf("stale OAuth callback corrupted updated connection: %+v", rec)
	}

	// Case 2: OAuth callback rejected if connection becomes busy before commit.
	startRes2, err := mgr.StartAuthorization(conn.StorageID, "http://localhost/cb")
	if err != nil {
		t.Fatal(err)
	}
	inCallback2 := make(chan struct{})
	releaseCallback2 := make(chan struct{})
	lastAuthMu.Lock()
	authObj2 := lastAuth
	lastAuthMu.Unlock()
	authObj2.onEnd = func(_ context.Context, code, _ string, persist storage.AuthPersistFunc, _ storage.AuthGuardFunc) error {
		close(inCallback2)
		<-releaseCallback2
		return persist(map[string]any{"client_id": "app-2"}, map[string]string{
			"account_id": "acc-busy", "refresh_token": "tok-" + code,
		}, storage.AuthPersistOptions{RequireMutable: true})
	}
	cbErr2 := make(chan error, 1)
	go func() {
		_, err := mgr.FinishAuthorization(context.Background(), "code-2", startRes2.State, "")
		cbErr2 <- err
	}()
	<-inCallback2
	rev, _ := mgr.Revision(conn.StorageID)
	guard, err := mgr.AcquireExecution(conn.StorageID, rev)
	if err != nil {
		t.Fatal(err)
	}
	close(releaseCallback2)
	if err := <-cbErr2; !errors.As(err, &fe) || fe.Code != fault.StorageBusy {
		t.Fatalf("expected busy OAuth callback to fail with STORAGE_BUSY, got %v", err)
	}

	// Case 3: In-flight token refresh (RequireMutable: false) succeeds while busy.
	if err := authObj2.persist(map[string]any{"client_id": "app-2"}, map[string]string{
		"account_id": "acc-live", "refresh_token": "rotated-while-busy",
	}, storage.AuthPersistOptions{RequireMutable: false}); err != nil {
		t.Fatalf("in-flight refresh during busy execution should succeed: %v", err)
	}
	guard.Release()
	rec, _ = mgr.Record(conn.StorageID)
	if rec.Credentials["refresh_token"] != "rotated-while-busy" {
		t.Fatalf("expected rotated refresh token, got %+v", rec.Credentials)
	}

	// Case 4: Expired OAuth session is rejected.
	startRes3, err := mgr.StartAuthorization(conn.StorageID, "http://localhost/cb")
	if err != nil {
		t.Fatal(err)
	}
	expired := t0.Add(11 * time.Minute)
	currentNow.Store(&expired)
	sid, err := mgr.FinishAuthorization(context.Background(), "code-3", startRes3.State, "")
	if sid != "" || !errors.As(err, &fe) || fe.Code != fault.Authentication {
		t.Fatalf("expected expired OAuth session to return AUTHENTICATION_ERROR, got sid=%q err=%v", sid, err)
	}
}

func TestPreferencesSizeLimitCheck(t *testing.T) {
	prefs := storage.DefaultPreferences()
	for i := range 101 {
		prefs.CloudDefaultLocations[fmt.Sprintf("s-%d", i)] = storage.CloudDefaultLocation{
			AccountID: "a",
			Location:  storage.RootLocation(),
		}
	}
	if err := storage.ValidatePreferencesSize(prefs); err == nil {
		t.Fatal("expected >100 cloud locations to fail")
	}

	big := storage.DefaultPreferences()
	for i := range 40 {
		big.CloudDefaultLocations[fmt.Sprintf("s-%d", i)] = storage.CloudDefaultLocation{
			AccountID: "a",
			Location:  storage.IDLocation(strings.Repeat("x", 4000)),
		}
	}
	if err := storage.ValidatePreferencesSize(big); err == nil {
		t.Fatal("expected >131072 byte preferences to fail")
	}

	tooManyPatch := storage.AppSettingsPatch{
		CloudDefaultLocsSet:   true,
		CloudDefaultLocations: make(map[string]*storage.CloudDefaultLocation, 101),
	}
	for i := range 101 {
		tooManyPatch.CloudDefaultLocations[fmt.Sprintf("s-%d", i)] = &storage.CloudDefaultLocation{
			AccountID: "a",
			Location:  storage.RootLocation(),
		}
	}
	if err := storage.ValidatePreferencesPatchSize(tooManyPatch); err == nil {
		t.Fatal("expected >100 patch cloud locations to fail")
	}

	badKeyPatch := storage.AppSettingsPatch{
		CloudDefaultLocsSet: true,
		CloudDefaultLocations: map[string]*storage.CloudDefaultLocation{
			"": nil,
		},
	}
	if err := storage.ValidatePreferencesPatchSize(badKeyPatch); err == nil {
		t.Fatal("expected empty cloud location key in patch to fail")
	}

	bigPatch := storage.AppSettingsPatch{
		CloudDefaultLocsSet:   true,
		CloudDefaultLocations: make(map[string]*storage.CloudDefaultLocation, 40),
	}
	for i := range 40 {
		bigPatch.CloudDefaultLocations[fmt.Sprintf("s-%d", i)] = &storage.CloudDefaultLocation{
			AccountID: "a",
			Location:  storage.IDLocation(strings.Repeat("x", 4000)),
		}
	}
	if err := storage.ValidatePreferencesPatchSize(bigPatch); err == nil {
		t.Fatal("expected >131072 byte patch preferences to fail")
	}

	validPatch := storage.AppSettingsPatch{
		CloudDefaultLocsSet: true,
		CloudDefaultLocations: map[string]*storage.CloudDefaultLocation{
			"c1": nil,
		},
	}
	if err := storage.ValidatePreferencesPatchSize(validPatch); err != nil {
		t.Fatalf("expected nil deletion patch to pass size check: %v", err)
	}
}
