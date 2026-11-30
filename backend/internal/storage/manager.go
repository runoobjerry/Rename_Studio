package storage

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
)

// Repository persists the atomic v3 storage state document.
type Repository interface {
	// Load returns (nil, nil) when the state file does not exist yet.
	Load() (*State, error)
	Save(state State) error
}

// CacheInvalidator decouples storage state changes from directory cache invalidation.
type CacheInvalidator interface {
	InvalidateConnection(storageID string)
	InvalidateRenameResources(storageID string, resources map[RenameResource]struct{})
	InvalidateAll()
}

type noopCacheInvalidator struct{}

func (noopCacheInvalidator) InvalidateConnection(string)                                   {}
func (noopCacheInvalidator) InvalidateRenameResources(string, map[RenameResource]struct{}) {}
func (noopCacheInvalidator) InvalidateAll()                                                {}

// ManagerOptions configures optional Manager collaborators.
type ManagerOptions struct {
	CacheInvalidator CacheInvalidator
	OnReset          func()
	Logger           *logging.Logger
	Now              func() time.Time
}

// Manager owns storage connections, preferences, revisions, auth/driver instances,
// and per-connection execution occupancy.
//
// Lock ordering: commitMu MUST always be acquired before mu.
// Network calls, filesystem config validation, repository persistence, and driver.Close()
// run outside mu so reads never stall on I/O.
type Manager struct {
	registry          *Registry
	repo              Repository
	defaultConnection Record
	cache             CacheInvalidator
	onReset           func()
	logger            *logging.Logger
	now               func() time.Time

	commitMu sync.Mutex

	mu                 sync.RWMutex
	state              State
	busy               map[string]bool
	renameReservations []*renameReservation
	committing         map[string]bool
	resetting          bool
	commitDone         chan struct{}
	drivers            map[string]*driverEntry
	closingDrivers     map[*driverEntry]struct{}
	auths              map[string]*authEntry
	authSeq            uint64
	authSessions       map[string]authSession
}

// Bootstrap loads existing state or initializes a new default-local state file.
func Bootstrap(registry *Registry, repo Repository, localRoot string, opts ManagerOptions) (*Manager, error) {
	defaultRec := Record{
		StorageID:    DefaultConnectionID,
		ProviderType: "local",
		Name:         DefaultConnectionName,
		Config:       map[string]any{"root_path": localRoot},
		Revision:     1,
		Credentials:  map[string]string{},
	}

	loaded, err := repo.Load()
	if err != nil {
		return nil, err
	}

	var initial State
	if loaded == nil {
		if err := os.MkdirAll(localRoot, 0o755); err != nil {
			return nil, &fault.Error{
				Code:    fault.Provider,
				Message: "Could not initialize the local storage root",
				Cause:   err,
			}
		}
		cfg, err := registry.ValidateConfig(defaultRec.ProviderType, defaultRec.Config)
		if err != nil {
			return nil, err
		}
		rec := CloneRecord(defaultRec)
		rec.Config = cfg
		initial = State{
			SchemaVersion:   StateSchemaVersion,
			Preferences:     DefaultPreferences(),
			Connections:     map[string]Record{rec.StorageID: rec},
			ConnectionOrder: []string{rec.StorageID},
		}
		if err := repo.Save(initial); err != nil {
			return nil, err
		}
	} else {
		existing, ok := loaded.Connections[DefaultConnectionID]
		if !ok || existing.ProviderType != defaultRec.ProviderType {
			return nil, &fault.Error{
				Code:    fault.Provider,
				Message: "Storage state is invalid; restore its backup before starting",
			}
		}
		normalized := CloneState(*loaded)
		if normalized.SchemaVersion == 0 {
			normalized.SchemaVersion = StateSchemaVersion
		}
		for id, rec := range normalized.Connections {
			cfg, err := registry.ValidateConfig(rec.ProviderType, rec.Config)
			if err != nil {
				return nil, &fault.Error{
					Code:    fault.Provider,
					Message: "Storage state is invalid; restore its backup before starting",
					Cause:   err,
				}
			}
			rec.Config = cfg
			normalized.Connections[id] = rec
		}
		initial = normalized
	}

	m := NewManager(registry, repo, initial, defaultRec, opts)
	m.log(slog.LevelInfo, "Storage", "Storage connections loaded connection_count=%d", len(initial.Connections))
	return m, nil
}

func NewManager(registry *Registry, repo Repository, state State, defaultConnection Record, opts ManagerOptions) *Manager {
	cache := opts.CacheInvalidator
	if cache == nil {
		cache = noopCacheInvalidator{}
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	cloned := CloneState(state)
	cloned.ConnectionOrder = normalizeOrder(cloned.ConnectionOrder, cloned.Connections)
	return &Manager{
		registry:          registry,
		repo:              repo,
		defaultConnection: CloneRecord(defaultConnection),
		cache:             cache,
		onReset:           opts.OnReset,
		logger:            opts.Logger,
		now:               now,
		state:             cloned,
		busy:              make(map[string]bool),
		committing:        make(map[string]bool),
		drivers:           make(map[string]*driverEntry),
		closingDrivers:    make(map[*driverEntry]struct{}),
		auths:             make(map[string]*authEntry),
		authSessions:      make(map[string]authSession),
	}
}

func (m *Manager) log(level slog.Level, module, format string, args ...any) {
	if m.logger != nil {
		m.logger.Printf(level, module, format, args...)
	}
}

func (m *Manager) Registry() *Registry { return m.registry }

func (m *Manager) ProviderDefinitions() []ProviderInfo {
	return m.registry.Definitions()
}

func (m *Manager) ValidateConfig(providerType string, config map[string]any) (map[string]any, error) {
	return m.registry.ValidateConfig(providerType, config)
}

func (m *Manager) StateSnapshot() State {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return CloneState(m.state)
}

func (m *Manager) Record(storageID string) (Record, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.state.Connections[storageID]
	if !ok {
		return Record{}, notFoundError()
	}
	return CloneRecord(rec), nil
}

func (m *Manager) Info(storageID string) (StorageInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.state.Connections[storageID]
	if !ok {
		return StorageInfo{}, notFoundError()
	}
	return rec.Info(m.busy[storageID]), nil
}

func (m *Manager) ListConnections() []StorageInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := make([]StorageInfo, 0, len(m.state.ConnectionOrder))
	for _, id := range m.state.ConnectionOrder {
		if rec, ok := m.state.Connections[id]; ok {
			list = append(list, rec.Info(m.busy[id]))
		}
	}
	return list
}

func (m *Manager) ProviderDefinition(storageID string) (ProviderDefinition, error) {
	m.mu.RLock()
	rec, ok := m.state.Connections[storageID]
	m.mu.RUnlock()
	if !ok {
		return ProviderDefinition{}, notFoundError()
	}
	return m.registry.Definition(rec.ProviderType)
}

func (m *Manager) Revision(storageID string) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.state.Connections[storageID]
	if !ok {
		return 0, notFoundError()
	}
	return rec.Revision, nil
}

func (m *Manager) EnsureMutable(storageID string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.state.Connections[storageID]; !ok {
		return notFoundError()
	}
	if m.busy[storageID] {
		return storageBusyError()
	}
	return nil
}

func (m *Manager) DirectoryCacheEnabled(storageID string) (bool, error) {
	def, err := m.ProviderDefinition(storageID)
	if err != nil {
		return false, err
	}
	if !def.CacheDirectories {
		return false, nil
	}
	auth, err := m.Auth(storageID, false)
	if err != nil {
		return false, err
	}
	if auth == nil {
		if !def.Info.BrowserAuth {
			return true, nil
		}
		rec, err := m.Record(storageID)
		if err != nil {
			return false, err
		}
		return rec.Credentials["refresh_token"] != "" && rec.Credentials["account_id"] != "", nil
	}
	return auth.Status().Connected, nil
}

func (m *Manager) beginConnectionCommit(
	storageID string,
	requireMutable bool,
	mutate func(st *State, cur Record) error,
) (chan struct{}, State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.state.Connections[storageID]; !ok {
		return nil, State{}, notFoundError()
	}
	if requireMutable && m.busy[storageID] {
		return nil, State{}, storageBusyError()
	}
	nextState := CloneState(m.state)
	cur := nextState.Connections[storageID]
	if err := mutate(&nextState, cur); err != nil {
		return nil, State{}, err
	}
	commitDone := make(chan struct{})
	m.committing[storageID] = true
	m.commitDone = commitDone
	return commitDone, nextState, nil
}

func (m *Manager) abortConnectionCommit(storageID string, commitDone chan struct{}) {
	m.mu.Lock()
	m.finishCommitLocked(storageID, false, commitDone)
	m.mu.Unlock()
}

func (m *Manager) finishCommitLocked(storageID string, reset bool, commitDone chan struct{}) {
	if reset {
		m.resetting = false
	} else {
		delete(m.committing, storageID)
	}
	if m.commitDone == commitDone {
		m.commitDone = nil
	}
	close(commitDone)
}

func pruneMismatchedCloudDefault(st *State, storageID string, rec *Record) {
	def, exists := st.Preferences.CloudDefaultLocations[storageID]
	if !exists {
		return
	}
	if rec == nil {
		delete(st.Preferences.CloudDefaultLocations, storageID)
		return
	}
	accID, hasAcc := rec.Credentials["account_id"]
	if !hasAcc || def.AccountID != accID {
		delete(st.Preferences.CloudDefaultLocations, storageID)
	}
}

func normalizeOrder(order []string, conns map[string]Record) []string {
	seen := make(map[string]bool, len(conns))
	out := make([]string, 0, len(conns))
	for _, id := range order {
		if _, ok := conns[id]; ok && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	var missing []string
	for id := range conns {
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	slices.Sort(missing)
	return append(out, missing...)
}

func newStorageID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40 // UUID version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return hex.EncodeToString(b[:]), nil
}

func notFoundError() error {
	return &fault.Error{
		Code:    fault.NotFound,
		Message: "Storage connection was not found",
		Details: map[string]any{"reason": "CONNECTION_NOT_FOUND", "params": map[string]any{}},
	}
}

func storageBusyError() error {
	return &fault.Error{
		Code:    fault.StorageBusy,
		Message: "This storage is executing a rename; try again after it finishes",
	}
}
