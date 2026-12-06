package storage_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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

func (r *hookRepo) saveCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.saves
}

type fakeDriver struct {
	storage.Driver
	providerType string
	closed       atomic.Int32
}

func (d *fakeDriver) ProviderType() string { return d.providerType }
func (d *fakeDriver) Close() error {
	d.closed.Add(1)
	return nil
}

type fakeAuth struct {
	mu         sync.Mutex
	tokenSeq   uint64
	configured bool
	tokens     *storage.TokenSet
	profile    storage.AccountProfile
	now        func() time.Time
	onExchange func(ctx context.Context, code, codeVerifier, redirectURI string) (storage.TokenSet, storage.AccountProfile, error)
	onRefresh  func(ctx context.Context, refreshToken, prevScope string) (storage.TokenSet, error)
}

func newFakeAuth(rec storage.Record, now func() time.Time) *fakeAuth {
	if now == nil {
		now = time.Now
	}
	_, hasClient := rec.Config["client_id"]
	a := &fakeAuth{
		configured: hasClient && rec.Config["client_id"] != nil && rec.Config["client_id"] != "",
		now:        now,
	}
	if rt := rec.Credentials["refresh_token"]; rt != "" {
		a.tokens = &storage.TokenSet{
			RefreshToken: rt,
			Scope:        rec.Credentials["scope"],
			ScopePresent: rec.Credentials["scope"] != "",
			ExpiresAt:    now(),
		}
		a.profile.ID = rec.Credentials["account_id"]
	}
	return a
}

func (a *fakeAuth) Status() storage.AuthorizationStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	var accID *string
	if a.profile.ID != "" {
		accID = new(a.profile.ID)
	}
	return storage.AuthorizationStatus{
		Configured:         a.configured,
		Connected:          a.tokens != nil,
		AccountID:          accID,
		AccountDisplayName: storage.ClonePtr(a.profile.DisplayName),
		AccountEmail:       storage.ClonePtr(a.profile.Email),
	}
}

func (a *fakeAuth) BuildAuthorizationURL(redirectURI, state, codeVerifier string) (string, error) {
	a.mu.Lock()
	configured := a.configured
	a.mu.Unlock()
	if !configured {
		return "", &fault.Error{Code: fault.Validation, Message: "Configure OAuth credentials first"}
	}
	return fmt.Sprintf("https://auth.example.test/?redirect_uri=%s&state=%s&verifier=%s", redirectURI, state, codeVerifier), nil
}

func (a *fakeAuth) ExchangeAndLoadProfile(ctx context.Context, code, codeVerifier, redirectURI string) (storage.TokenSet, storage.AccountProfile, error) {
	a.mu.Lock()
	fn := a.onExchange
	now := a.now()
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, code, codeVerifier, redirectURI)
	}
	return storage.TokenSet{
		AccessToken:  "access-" + code,
		RefreshToken: "refresh-" + code,
		ExpiresAt:    now.Add(time.Hour),
	}, storage.AccountProfile{ID: "acc-" + code}, nil
}

func (a *fakeAuth) RefreshTokens(ctx context.Context, refreshToken, prevScope string) (storage.TokenSet, error) {
	a.mu.Lock()
	fn := a.onRefresh
	now := a.now()
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, refreshToken, prevScope)
	}
	return storage.TokenSet{
		AccessToken:  "refreshed-access",
		RefreshToken: refreshToken,
		Scope:        prevScope,
		ExpiresAt:    now.Add(time.Hour),
	}, nil
}

func (a *fakeAuth) TokenSnapshot() (storage.TokenSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tokens == nil {
		return storage.TokenSnapshot{}, &fault.Error{
			Code:    fault.Authentication,
			Message: "Account is not connected",
			Details: map[string]any{"reason": "ACCOUNT_NOT_CONNECTED", "params": map[string]any{}},
		}
	}
	return storage.TokenSnapshot{
		Version:      a.tokenSeq,
		AccessToken:  a.tokens.AccessToken,
		RefreshToken: a.tokens.RefreshToken,
		Scope:        a.tokens.Scope,
		Usable:       a.tokens.AccessToken != "" && !a.tokens.ExpiresSoon(a.now(), time.Minute),
	}, nil
}

func (a *fakeAuth) ApplyCredentials(tokens storage.TokenSet, profile storage.AccountProfile) {
	a.mu.Lock()
	a.tokens = new(tokens)
	a.tokenSeq++
	a.profile = storage.AccountProfile{
		ID:          profile.ID,
		DisplayName: storage.ClonePtr(profile.DisplayName),
		Email:       storage.ClonePtr(profile.Email),
	}
	a.mu.Unlock()
}

func (a *fakeAuth) ApplyTokens(tokens storage.TokenSet) {
	a.mu.Lock()
	a.tokens = new(tokens)
	a.tokenSeq++
	a.mu.Unlock()
}

func (a *fakeAuth) ClearCredentials() {
	a.mu.Lock()
	a.tokens = nil
	a.tokenSeq++
	a.profile = storage.AccountProfile{}
	a.mu.Unlock()
}

func (a *fakeAuth) setHooks(
	onExchange func(ctx context.Context, code, codeVerifier, redirectURI string) (storage.TokenSet, storage.AccountProfile, error),
	onRefresh func(ctx context.Context, refreshToken, prevScope string) (storage.TokenSet, error),
) {
	a.mu.Lock()
	a.onExchange = onExchange
	a.onRefresh = onRefresh
	a.mu.Unlock()
}

func registerMockOAuthProvider(
	t *testing.T,
	reg *storage.Registry,
	providerType string,
	acceptsSecret bool,
	now func() time.Time,
	onCreate func(storageID string, auth *fakeAuth),
) {
	t.Helper()
	err := reg.Register(storage.ProviderDefinition{
		Info: storage.ProviderInfo{
			ProviderType: providerType,
			Locations:    []string{"root", "id"},
			BrowserAuth:  true,
			CanRename:    true,
		},
		CacheDirectories:    true,
		AcceptsClientSecret: acceptsSecret,
		ValidateConfig: func(cfg map[string]any) (map[string]any, error) {
			out := storage.CloneConfig(cfg)
			if s, ok := out["client_id"].(string); ok {
				out["client_id"] = strings.TrimSpace(s)
			}
			return out, nil
		},
		AuthFactory: func(record storage.Record) (storage.AuthService, error) {
			a := newFakeAuth(record, now)
			if onCreate != nil {
				onCreate(record.StorageID, a)
			}
			return a, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func connectMockOAuth(t *testing.T, mgr *storage.Manager, storageID, code string) {
	t.Helper()
	started, err := mgr.StartAuthorization(storageID, "http://localhost/cb")
	if err != nil {
		t.Fatalf("StartAuthorization failed: %v", err)
	}
	if _, err := mgr.FinishAuthorization(t.Context(), code, started.State, ""); err != nil {
		t.Fatalf("FinishAuthorization failed: %v", err)
	}
}

func hasFaultCode(err error, code fault.Code) bool {
	fe, ok := errors.AsType[*fault.Error](err)
	return ok && fe.Code == code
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

func TestBootstrapCreatesDefaultLocalAndRestoresExistingState(t *testing.T) {
	tmp := t.TempDir()
	localRoot := filepath.Join(tmp, "files")
	stateFile := filepath.Join(tmp, "storages.json")

	mgr, _, _ := makeTestManager(t, localRoot, stateFile, storage.ManagerOptions{})
	snap := mgr.StateSnapshot()
	if !slices.Equal(snap.ConnectionOrder, []string{"default-local"}) {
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
		if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.Provider {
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
	reg, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}
	registerMockOAuthProvider(t, reg, "mock_secret_oauth", true, nil, nil)
	cache := &spyCache{}
	repo := &hookRepo{base: statefile.New(stateFile, nil)}
	mgr, err := storage.Bootstrap(reg, repo, filepath.Join(tmp, "files"), storage.ManagerOptions{CacheInvalidator: cache})
	if err != nil {
		t.Fatal(err)
	}

	// OneDrive does not accept client_secret; secret-enabled provider does.
	if _, err := mgr.Create(storage.CreateRequest{
		ProviderType: "onedrive", Name: "OD", Config: map[string]any{}, ClientSecret: new("secret"),
	}); err == nil {
		t.Fatal("expected onedrive to reject client_secret")
	}
	gd, err := mgr.Create(storage.CreateRequest{
		ProviderType: "mock_secret_oauth", Name: "GD", Config: map[string]any{"client_id": "  id-1  "}, ClientSecret: new("sec-1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !gd.HasClientSecret || gd.Config["client_id"] != "id-1" {
		t.Fatalf("unexpected info: %+v", gd)
	}
	if _, hasSecretInConfig := gd.Config["client_secret"]; hasSecretInConfig {
		t.Fatalf("secret leaked into config")
	}

	// Authorize account and save cloud default.
	connectMockOAuth(t, mgr, gd.StorageID, "a")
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
		{Name: new("GD")},
		{Config: map[string]any{"client_id": "  id-1  "}},
		{ClientSecret: new("sec-1")},
	} {
		if _, err := mgr.Update(gd.StorageID, req); err != nil {
			t.Fatalf("unchanged update failed: %+v -> %v", req, err)
		}
	}
	repo.setOnSave(nil)

	// Name-only update preserves revision, credentials, and cloud default.
	beforeRec, _ := mgr.Record(gd.StorageID)
	renamed, err := mgr.Update(gd.StorageID, storage.UpdateRequest{Name: new("GD Renamed")})
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Revision != beforeRec.Revision || renamed.Name != "GD Renamed" {
		t.Fatalf("name-only update changed revision: %+v vs %+v", renamed, beforeRec)
	}
	afterNameRec, _ := mgr.Record(gd.StorageID)
	if afterNameRec.Credentials["refresh_token"] != "refresh-a" {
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
	if !maps.Equal(afterCfgRec.Credentials, map[string]string{"client_secret": "sec-1"}) {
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
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.Validation || fe.Details["reason"] != "DEFAULT_CONNECTION_DELETE_FORBIDDEN" {
		t.Fatalf("expected DEFAULT_CONNECTION_DELETE_FORBIDDEN, got %v", err)
	}

	// Can delete non-default connection and clean up secret on disk.
	if err := mgr.Delete(gd.StorageID); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Info(gd.StorageID); err == nil {
		t.Fatal("deleted connection still exists")
	}
	rawDisk, _ := os.ReadFile(stateFile)
	if strings.Contains(string(rawDisk), "sec-1") {
		t.Fatal("client_secret remained on disk after delete")
	}
}

func TestAppSettingsAccountIsolationAndFailedSave(t *testing.T) {
	tmp := t.TempDir()
	stateFile := filepath.Join(tmp, "storages.json")
	reg, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}
	var lastAuth *fakeAuth
	registerMockOAuthProvider(t, reg, "mock_oauth", false, nil, func(_ string, a *fakeAuth) {
		lastAuth = a
	})
	repo := &hookRepo{base: statefile.New(stateFile, nil)}
	mgr, err := storage.Bootstrap(reg, repo, filepath.Join(tmp, "files"), storage.ManagerOptions{})
	if err != nil {
		t.Fatal(err)
	}

	cloud, err := mgr.Create(storage.CreateRequest{
		ProviderType: "mock_oauth", Name: "Cloud", Config: map[string]any{"client_id": "app"},
	})
	if err != nil {
		t.Fatal(err)
	}
	connectMockOAuth(t, mgr, cloud.StorageID, "a")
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
	lastAuth.setHooks(nil, func(_ context.Context, _ string, _ string) (storage.TokenSet, error) {
		return storage.TokenSet{
			AccessToken:  "access-rotated",
			RefreshToken: "refresh-rotated",
			ExpiresAt:    time.Now().Add(time.Hour),
		}, nil
	})
	ts, err := mgr.TokenSource(cloud.StorageID)
	if err != nil {
		t.Fatal(err)
	}
	if tok, err := ts.AccessToken(t.Context(), true); err != nil || tok != "access-rotated" {
		t.Fatalf("refresh rotation failed: tok=%q err=%v", tok, err)
	}
	if rev, _ := mgr.Revision(cloud.StorageID); rev != revAfterConnect {
		t.Fatalf("refresh token rotation changed revision: %d -> %d", revAfterConnect, rev)
	}
	if mgr.AppSettings().Preferences.CloudDefaultLocations[cloud.StorageID].Location.Value != "folder-a" {
		t.Fatalf("refresh token rotation lost cloud default")
	}

	// Switching to acc-b bumps revision and clears acc-a's default.
	connectMockOAuth(t, mgr, cloud.StorageID, "b")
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
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.StorageChanged {
		t.Fatalf("expected STORAGE_CONNECTION_CHANGED, got %v", err)
	}

	// Saving unsupported location kind (path on mock_oauth) fails with VALIDATION_ERROR.
	_, err = mgr.UpdateAppSettings(storage.AppSettingsPatch{
		CloudDefaultLocsSet: true,
		CloudDefaultLocations: map[string]*storage.CloudDefaultLocation{
			cloud.StorageID: {AccountID: "acc-b", Location: storage.PathLocation("sub")},
		},
	})
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.Validation {
		t.Fatalf("expected VALIDATION_ERROR for unsupported location kind, got %v", err)
	}

	// Failed save keeps previous memory state and disk bytes.
	before := mgr.StateSnapshot()
	diskBefore, _ := os.ReadFile(stateFile)
	repo.setOnSave(func(storage.State) error {
		return &fault.Error{Code: fault.Provider, Message: "disk full"}
	})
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
	reg, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}
	registerMockOAuthProvider(t, reg, "mock_a", false, nil, nil)
	registerMockOAuthProvider(t, reg, "mock_b", false, nil, nil)
	mgr, err := storage.Bootstrap(reg, statefile.New(filepath.Join(tmp, "storages.json"), nil), filepath.Join(tmp, "files"), storage.ManagerOptions{})
	if err != nil {
		t.Fatal(err)
	}

	first, _ := mgr.Create(storage.CreateRequest{ProviderType: "mock_a", Name: "First", Config: map[string]any{"client_id": "a"}})
	second, _ := mgr.Create(storage.CreateRequest{ProviderType: "mock_a", Name: "Second", Config: map[string]any{"client_id": "b"}})
	otherProvider, _ := mgr.Create(storage.CreateRequest{ProviderType: "mock_b", Name: "Other", Config: map[string]any{"client_id": "c"}})

	connectMockOAuth(t, mgr, first.StorageID, "shared")

	started, err := mgr.StartAuthorization(second.StorageID, "http://localhost/cb")
	if err != nil {
		t.Fatal(err)
	}
	_, err = mgr.FinishAuthorization(t.Context(), "shared", started.State, "")
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.AccountAlreadyConnected ||
		fe.Details["storage_id"] != first.StorageID || fe.Details["storage_name"] != "First" {
		t.Fatalf("expected STORAGE_ACCOUNT_ALREADY_CONNECTED, got %v", err)
	}
	if st, _ := mgr.AuthStatus(second.StorageID); st.Connected {
		t.Fatal("rejected duplicate account must not be connected in memory")
	}

	// Same account_id on a different provider is allowed.
	connectMockOAuth(t, mgr, otherProvider.StorageID, "shared")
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
		Name: new("Edited"), Config: map[string]any{"root_path": altDir},
	}); err != nil {
		t.Fatal(err)
	}
	extra, err := mgr.Create(storage.CreateRequest{
		ProviderType: "google_drive", Name: "Cloud", Config: map[string]any{"client_id": "app"}, ClientSecret: new("secret-to-wipe"),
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
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.StorageBusy {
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
	rawDisk, _ := os.ReadFile(stateFile)
	if strings.Contains(string(rawDisk), "secret-to-wipe") {
		t.Fatal("client_secret survived factory reset on disk")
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
	for range workers {
		wg.Go(func() {
			<-start
			g, err := mgr.AcquireExecution(storage.DefaultConnectionID, 1)
			if err == nil {
				acquired.Add(1)
				holderMu.Lock()
				holder = g
				holderMu.Unlock()
				return
			}
			if fe, ok := errors.AsType[*fault.Error](err); ok && fe.Code == fault.StorageBusy {
				busyErrs.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	close(start)
	wg.Wait()

	if acquired.Load() != 1 || busyErrs.Load() != workers-1 {
		t.Fatalf("expected 1 acquired and %d busy, got acquired=%d busy=%d", workers-1, acquired.Load(), busyErrs.Load())
	}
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
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.StorageChanged {
		t.Fatalf("expected STORAGE_CONNECTION_CHANGED after commit, got %v", err)
	}
}

func TestConcurrencyParallelMutationsDoNotLoseUpdates(t *testing.T) {
	tmp := t.TempDir()
	stateFile := filepath.Join(tmp, "storages.json")
	mgr, _, _ := makeTestManager(t, filepath.Join(tmp, "files"), stateFile, storage.ManagerOptions{})

	const creates = 12
	var wg sync.WaitGroup
	for i := range creates {
		wg.Go(func() {
			if _, err := mgr.Create(storage.CreateRequest{
				ProviderType: "onedrive",
				Name:         fmt.Sprintf("Conn-%d", i),
				Config:       map[string]any{"client_id": fmt.Sprintf("id-%d", i)},
			}); err != nil {
				t.Errorf("create %d failed: %v", i, err)
			}
		})
	}
	for i := range 10 {
		wg.Go(func() {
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
		})
	}
	wg.Wait()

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
		DriverFactory: func(_ storage.Record, _ storage.TokenSource) (storage.Driver, error) {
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

	lease3, err := mgr.AcquireDriver(conn.StorageID)
	if err != nil {
		t.Fatal(err)
	}
	closeDone := make(chan error, 1)
	go func() {
		closeDone <- mgr.Close(t.Context())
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

func TestOAuthOrchestrationConcurrencyRollbackAndDisconnect(t *testing.T) {
	tmp := t.TempDir()
	stateFile := filepath.Join(tmp, "storages.json")
	reg, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}

	var currentNow atomic.Pointer[time.Time]
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	currentNow.Store(&t0)
	nowFn := func() time.Time { return *currentNow.Load() }

	var authMu sync.Mutex
	var lastAuth *fakeAuth
	registerMockOAuthProvider(t, reg, "mock_oauth", true, nowFn, func(_ string, a *fakeAuth) {
		authMu.Lock()
		lastAuth = a
		authMu.Unlock()
	})
	getAuth := func() *fakeAuth {
		authMu.Lock()
		defer authMu.Unlock()
		return lastAuth
	}

	repo := &hookRepo{base: statefile.New(stateFile, nil)}
	mgr, err := storage.Bootstrap(reg, repo, filepath.Join(tmp, "files"), storage.ManagerOptions{Now: nowFn})
	if err != nil {
		t.Fatal(err)
	}

	conn, err := mgr.Create(storage.CreateRequest{
		ProviderType: "mock_oauth",
		Name:         "OAuth",
		Config:       map[string]any{"client_id": "app-1"},
		ClientSecret: new("sec-1"),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Case 1: Callback mid-flight when config changes is rejected with STORAGE_CONNECTION_CHANGED.
	start1, err := mgr.StartAuthorization(conn.StorageID, "http://localhost/cb")
	if err != nil {
		t.Fatal(err)
	}
	inFlight1 := make(chan struct{})
	release1 := make(chan struct{})
	getAuth().setHooks(func(_ context.Context, code, _, _ string) (storage.TokenSet, storage.AccountProfile, error) {
		close(inFlight1)
		<-release1
		return storage.TokenSet{AccessToken: "a1", RefreshToken: "r1", ExpiresAt: nowFn().Add(time.Hour)}, storage.AccountProfile{ID: "acc-old"}, nil
	}, nil)

	cbErr1 := make(chan error, 1)
	go func() {
		_, err := mgr.FinishAuthorization(t.Context(), "code-1", start1.State, "")
		cbErr1 <- err
	}()
	<-inFlight1
	if _, err := mgr.Update(conn.StorageID, storage.UpdateRequest{Config: map[string]any{"client_id": "app-2"}}); err != nil {
		t.Fatal(err)
	}
	close(release1)
	if fe, ok := errors.AsType[*fault.Error](<-cbErr1); !ok || fe.Code != fault.StorageChanged {
		t.Fatalf("expected stale callback after config change to fail with STORAGE_CONNECTION_CHANGED, got %v", fe)
	}
	rec, _ := mgr.Record(conn.StorageID)
	if rec.Config["client_id"] != "app-2" || !maps.Equal(rec.Credentials, map[string]string{"client_secret": "sec-1"}) {
		t.Fatalf("stale callback corrupted updated connection: %+v", rec)
	}

	// Case 2: Callback mid-flight when DisconnectAuthorization runs (防幽灵重连) is rejected.
	start2, err := mgr.StartAuthorization(conn.StorageID, "http://localhost/cb")
	if err != nil {
		t.Fatal(err)
	}
	inFlight2 := make(chan struct{})
	release2 := make(chan struct{})
	getAuth().setHooks(func(_ context.Context, code, _, _ string) (storage.TokenSet, storage.AccountProfile, error) {
		close(inFlight2)
		<-release2
		return storage.TokenSet{AccessToken: "a2", RefreshToken: "r2", ExpiresAt: nowFn().Add(time.Hour)}, storage.AccountProfile{ID: "acc-ghost"}, nil
	}, nil)

	cbErr2 := make(chan error, 1)
	go func() {
		_, err := mgr.FinishAuthorization(t.Context(), "code-2", start2.State, "")
		cbErr2 <- err
	}()
	<-inFlight2
	if err := mgr.DisconnectAuthorization(conn.StorageID); err != nil {
		t.Fatal(err)
	}
	close(release2)
	if err := <-cbErr2; !hasFaultCode(err, fault.StorageChanged) {
		t.Fatalf("expected callback after disconnect to fail with STORAGE_CONNECTION_CHANGED, got %v", err)
	}
	if st, _ := mgr.AuthStatus(conn.StorageID); st.Connected {
		t.Fatal("ghost reconnect left auth connected")
	}

	// Case 3: Callback mid-flight when connection becomes busy is rejected with STORAGE_BUSY.
	start3, err := mgr.StartAuthorization(conn.StorageID, "http://localhost/cb")
	if err != nil {
		t.Fatal(err)
	}
	inFlight3 := make(chan struct{})
	release3 := make(chan struct{})
	getAuth().setHooks(func(_ context.Context, code, _, _ string) (storage.TokenSet, storage.AccountProfile, error) {
		close(inFlight3)
		<-release3
		return storage.TokenSet{AccessToken: "a3", RefreshToken: "r3", ExpiresAt: nowFn().Add(time.Hour)}, storage.AccountProfile{ID: "acc-busy"}, nil
	}, nil)

	cbErr3 := make(chan error, 1)
	go func() {
		_, err := mgr.FinishAuthorization(t.Context(), "code-3", start3.State, "")
		cbErr3 <- err
	}()
	<-inFlight3
	rev, _ := mgr.Revision(conn.StorageID)
	guard, err := mgr.AcquireExecution(conn.StorageID, rev)
	if err != nil {
		t.Fatal(err)
	}
	close(release3)
	if err := <-cbErr3; !hasFaultCode(err, fault.StorageBusy) {
		t.Fatalf("expected busy callback to fail with STORAGE_BUSY, got %v", err)
	}
	guard.Release()
	if st, _ := mgr.AuthStatus(conn.StorageID); st.Connected {
		t.Fatal("busy callback must not leave auth connected")
	}

	// Case 4: Failed disk save on callback & disconnect preserves committed memory and disk state.
	getAuth().setHooks(nil, nil)
	start4, err := mgr.StartAuthorization(conn.StorageID, "http://localhost/cb")
	if err != nil {
		t.Fatal(err)
	}
	diskBefore, _ := os.ReadFile(stateFile)
	repo.setOnSave(func(storage.State) error {
		return &fault.Error{Code: fault.Provider, Message: "disk error"}
	})
	if _, err := mgr.FinishAuthorization(t.Context(), "save-fail", start4.State, ""); !hasFaultCode(err, fault.Provider) {
		t.Fatalf("expected PROVIDER_ERROR on callback save failure, got %v", err)
	}
	if st, _ := mgr.AuthStatus(conn.StorageID); st.Connected {
		t.Fatal("failed callback save published uncommitted tokens")
	}
	diskAfter, _ := os.ReadFile(stateFile)
	if string(diskAfter) != string(diskBefore) {
		t.Fatal("disk state changed on failed callback save")
	}

	// Connect successfully, then fail DisconnectAuthorization save.
	repo.setOnSave(nil)
	connectMockOAuth(t, mgr, conn.StorageID, "live")
	diskConnected, _ := os.ReadFile(stateFile)
	if strings.Contains(string(diskConnected), "access-live") {
		t.Fatal("access_token must never be persisted to disk")
	}
	repo.setOnSave(func(storage.State) error {
		return &fault.Error{Code: fault.Provider, Message: "disk error"}
	})
	if err := mgr.DisconnectAuthorization(conn.StorageID); !hasFaultCode(err, fault.Provider) {
		t.Fatalf("expected PROVIDER_ERROR on disconnect save failure, got %v", err)
	}
	if st, _ := mgr.AuthStatus(conn.StorageID); !st.Connected {
		t.Fatal("failed disconnect save cleared memory session")
	}
	repo.setOnSave(nil)

	// Case 5: Replaced, expired, and local disconnect checks.
	older, err := mgr.StartAuthorization(conn.StorageID, "http://localhost/cb")
	if err != nil {
		t.Fatal(err)
	}
	newer, err := mgr.StartAuthorization(conn.StorageID, "http://localhost/cb")
	if err != nil {
		t.Fatal(err)
	}
	if sid, err := mgr.FinishAuthorization(t.Context(), "c", older.State, ""); sid != "" || !hasFaultCode(err, fault.Authentication) {
		t.Fatalf("expected replaced state to return AUTHENTICATION_ERROR, got sid=%q err=%v", sid, err)
	}
	expired := t0.Add(11 * time.Minute)
	currentNow.Store(&expired)
	if sid, err := mgr.FinishAuthorization(t.Context(), "c", newer.State, ""); sid != "" || !hasFaultCode(err, fault.Authentication) {
		t.Fatalf("expected expired state to return AUTHENTICATION_ERROR, got sid=%q err=%v", sid, err)
	}
	if err := mgr.DisconnectAuthorization(storage.DefaultConnectionID); !hasFaultCode(err, fault.Validation) {
		t.Fatalf("expected local disconnect to return VALIDATION_ERROR, got %v", err)
	}
}

func TestManagedTokenSourceSingleFlightRotationRevocationAndFencing(t *testing.T) {
	tmp := t.TempDir()
	stateFile := filepath.Join(tmp, "storages.json")
	reg, err := provider.Registry()
	if err != nil {
		t.Fatal(err)
	}

	var currentNow atomic.Pointer[time.Time]
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	currentNow.Store(&t0)
	nowFn := func() time.Time { return *currentNow.Load() }

	var authMu sync.Mutex
	var lastAuth *fakeAuth
	registerMockOAuthProvider(t, reg, "mock_oauth", true, nowFn, func(_ string, a *fakeAuth) {
		authMu.Lock()
		lastAuth = a
		authMu.Unlock()
	})
	getAuth := func() *fakeAuth {
		authMu.Lock()
		defer authMu.Unlock()
		return lastAuth
	}

	repo := &hookRepo{base: statefile.New(stateFile, nil)}
	mgr, err := storage.Bootstrap(reg, repo, filepath.Join(tmp, "files"), storage.ManagerOptions{Now: nowFn})
	if err != nil {
		t.Fatal(err)
	}

	conn, err := mgr.Create(storage.CreateRequest{
		ProviderType: "mock_oauth",
		Name:         "OAuth",
		Config:       map[string]any{"client_id": "app"},
		ClientSecret: new("sec-1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	connectMockOAuth(t, mgr, conn.StorageID, "init")

	// Case 1: Concurrent refreshes coalesce into 1 RefreshTokens call; unchanged refresh_token skips disk save.
	var refreshCalls atomic.Int32
	refreshEntered := make(chan struct{}, 1)
	releaseRefresh := make(chan struct{})
	getAuth().setHooks(nil, func(_ context.Context, refreshToken, prevScope string) (storage.TokenSet, error) {
		refreshCalls.Add(1)
		select {
		case refreshEntered <- struct{}{}:
		default:
		}
		<-releaseRefresh
		return storage.TokenSet{
			AccessToken:  "coalesced-access",
			RefreshToken: refreshToken,
			Scope:        prevScope,
			ExpiresAt:    nowFn().Add(time.Hour),
		}, nil
	})
	// Expire current access token to trigger refresh path.
	t1 := t0.Add(2 * time.Hour)
	currentNow.Store(&t1)

	ts, err := mgr.TokenSource(conn.StorageID)
	if err != nil {
		t.Fatal(err)
	}
	savesBefore := repo.saveCount()
	const workers = 8
	tokens := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			tokens[i], errs[i] = ts.AccessToken(t.Context(), false)
		})
	}
	<-refreshEntered
	time.Sleep(15 * time.Millisecond)
	close(releaseRefresh)
	wg.Wait()

	if refreshCalls.Load() != 1 {
		t.Fatalf("expected 1 coalesced refresh call, got %d", refreshCalls.Load())
	}
	for i := range workers {
		if errs[i] != nil || tokens[i] != "coalesced-access" {
			t.Fatalf("worker %d: tok=%q err=%v", i, tokens[i], errs[i])
		}
	}
	if repo.saveCount() != savesBefore {
		t.Fatalf("unchanged refresh_token should not trigger disk save: before=%d after=%d", savesBefore, repo.saveCount())
	}
	// Fast path returns cached token without invoking RefreshTokens.
	if tok, err := ts.AccessToken(t.Context(), false); err != nil || tok != "coalesced-access" || refreshCalls.Load() != 1 {
		t.Fatalf("fast path unexpectedly refreshed: tok=%q err=%v calls=%d", tok, err, refreshCalls.Load())
	}

	// Case 2: Rotated refresh_token saves while busy without bumping revision; failed save keeps old token.
	revBefore, _ := mgr.Revision(conn.StorageID)
	guard, err := mgr.AcquireExecution(conn.StorageID, revBefore)
	if err != nil {
		t.Fatal(err)
	}
	getAuth().setHooks(nil, func(_ context.Context, _, prevScope string) (storage.TokenSet, error) {
		return storage.TokenSet{
			AccessToken:  "rotated-access",
			RefreshToken: "rotated-refresh",
			Scope:        prevScope,
			ExpiresAt:    nowFn().Add(time.Hour),
		}, nil
	})
	repo.setOnSave(func(storage.State) error {
		return &fault.Error{Code: fault.Provider, Message: "disk full"}
	})
	if _, err := ts.AccessToken(t.Context(), true); err == nil {
		t.Fatal("expected save failure on rotated refresh token")
	}
	if tok, err := ts.AccessToken(t.Context(), false); err != nil || tok != "coalesced-access" {
		t.Fatalf("failed rotation save corrupted memory token: tok=%q err=%v", tok, err)
	}
	repo.setOnSave(nil)
	if tok, err := ts.AccessToken(t.Context(), true); err != nil || tok != "rotated-access" {
		t.Fatalf("rotated refresh while busy failed: tok=%q err=%v", tok, err)
	}
	guard.Release()
	rec, _ := mgr.Record(conn.StorageID)
	if rec.Revision != revBefore || rec.Credentials["refresh_token"] != "rotated-refresh" {
		t.Fatalf("unexpected record after busy rotation: %+v", rec)
	}

	// Case 3: Late refresh success after replacement account login is rejected with STORAGE_CONNECTION_CHANGED.
	lateEntered := make(chan struct{})
	releaseLate := make(chan struct{})
	getAuth().setHooks(nil, func(_ context.Context, _, _ string) (storage.TokenSet, error) {
		close(lateEntered)
		<-releaseLate
		return storage.TokenSet{
			AccessToken:  "late-access",
			RefreshToken: "late-refresh",
			ExpiresAt:    nowFn().Add(time.Hour),
		}, nil
	})
	lateErr := make(chan error, 1)
	go func() {
		_, err := ts.AccessToken(t.Context(), true)
		lateErr <- err
	}()
	<-lateEntered
	connectMockOAuth(t, mgr, conn.StorageID, "replacement")
	close(releaseLate)
	if err := <-lateErr; !hasFaultCode(err, fault.StorageChanged) {
		t.Fatalf("expected STORAGE_CONNECTION_CHANGED for late refresh, got %v", err)
	}
	rec, _ = mgr.Record(conn.StorageID)
	if rec.Credentials["account_id"] != "acc-replacement" || rec.Credentials["refresh_token"] != "refresh-replacement" {
		t.Fatalf("late refresh overwrote replacement account: %+v", rec.Credentials)
	}

	// Case 4: Late refresh revocation after same-account re-auth cannot disconnect the new login.
	revokeEntered := make(chan struct{})
	releaseRevoke := make(chan struct{})
	getAuth().setHooks(nil, func(_ context.Context, _, _ string) (storage.TokenSet, error) {
		close(revokeEntered)
		<-releaseRevoke
		return storage.TokenSet{}, &fault.Error{Code: fault.Authentication, Message: "revoked"}
	})
	revokeErr := make(chan error, 1)
	go func() {
		_, err := ts.AccessToken(t.Context(), true)
		revokeErr <- err
	}()
	<-revokeEntered
	// Re-authorize the SAME account_id ("acc-replacement"); revision stays unchanged, generation bumps.
	connectMockOAuth(t, mgr, conn.StorageID, "replacement")
	revAfterReauth, _ := mgr.Revision(conn.StorageID)
	close(releaseRevoke)
	if err := <-revokeErr; !hasFaultCode(err, fault.StorageChanged) {
		t.Fatalf("expected STORAGE_CONNECTION_CHANGED for late revocation, got %v", err)
	}
	if st, _ := mgr.AuthStatus(conn.StorageID); !st.Connected {
		t.Fatal("late refresh revocation disconnected re-authorized login")
	}
	if rev, _ := mgr.Revision(conn.StorageID); rev != revAfterReauth {
		t.Fatalf("revision changed after fenced revocation: got %d want %d", rev, revAfterReauth)
	}

	// Case 5: Transient refresh failure preserves session; real revocation clears credentials while busy and bumps revision.
	getAuth().setHooks(nil, func(_ context.Context, _, _ string) (storage.TokenSet, error) {
		return storage.TokenSet{}, &fault.Error{Code: fault.RateLimit, Message: "rate limited"}
	})
	if _, err := ts.AccessToken(t.Context(), true); !hasFaultCode(err, fault.RateLimit) {
		t.Fatalf("expected RATE_LIMIT_ERROR, got %v", err)
	}
	if st, _ := mgr.AuthStatus(conn.StorageID); !st.Connected {
		t.Fatal("transient refresh failure disconnected session")
	}

	guard2, err := mgr.AcquireExecution(conn.StorageID, revAfterReauth)
	if err != nil {
		t.Fatal(err)
	}
	getAuth().setHooks(nil, func(_ context.Context, _, _ string) (storage.TokenSet, error) {
		return storage.TokenSet{}, &fault.Error{Code: fault.Authentication, Message: "invalid_grant"}
	})
	if _, err := ts.AccessToken(t.Context(), true); !hasFaultCode(err, fault.Authentication) {
		t.Fatalf("expected AUTHENTICATION_ERROR on revocation, got %v", err)
	}
	guard2.Release()
	if st, _ := mgr.AuthStatus(conn.StorageID); st.Connected {
		t.Fatal("revocation did not clear memory session")
	}
	rec, _ = mgr.Record(conn.StorageID)
	if rec.Revision != revAfterReauth+1 || !maps.Equal(rec.Credentials, map[string]string{"client_secret": "sec-1"}) {
		t.Fatalf("revocation did not clear account credentials and bump revision: %+v", rec)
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
