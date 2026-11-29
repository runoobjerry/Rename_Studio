package storage

import (
	"log/slog"
	"reflect"
	"slices"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

func (m *Manager) AppSettings() AppSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return AppSettings{Preferences: ClonePreferences(m.state.Preferences)}
}

// UpdateAppSettings merges partial preference changes and commits them atomically.
func (m *Manager) UpdateAppSettings(patch AppSettingsPatch) (AppSettings, error) {
	m.commitMu.Lock()
	defer m.commitMu.Unlock()

	type connMeta struct {
		providerType string
		accountID    string
		hasAccount   bool
	}

	m.mu.RLock()
	prefs := ClonePreferences(m.state.Preferences)
	var patchedConns map[string]connMeta
	if patch.CloudDefaultLocsSet {
		patchedConns = make(map[string]connMeta, len(patch.CloudDefaultLocations))
		for storageID, loc := range patch.CloudDefaultLocations {
			if loc == nil {
				continue
			}
			if rec, ok := m.state.Connections[storageID]; ok {
				accID, hasAcc := rec.Credentials["account_id"]
				patchedConns[storageID] = connMeta{
					providerType: rec.ProviderType,
					accountID:    accID,
					hasAccount:   hasAcc,
				}
			}
		}
	}
	m.mu.RUnlock()

	if patch.LanguageSet {
		prefs.Language = patch.Language
	}
	if patch.ThemeSet {
		prefs.Theme = patch.Theme
	}
	if patch.CompactRuleEditorSet {
		prefs.CompactRuleEditor = patch.CompactRuleEditor
	}
	if patch.CloudDefaultLocsSet {
		for storageID, loc := range patch.CloudDefaultLocations {
			if loc == nil {
				delete(prefs.CloudDefaultLocations, storageID)
				continue
			}
			meta, ok := patchedConns[storageID]
			if !ok {
				return AppSettings{}, notFoundError()
			}
			if !meta.hasAccount || loc.AccountID != meta.accountID {
				return AppSettings{}, &fault.Error{
					Code:    fault.StorageChanged,
					Message: "Default location belongs to a different account",
				}
			}
			def, err := m.registry.Definition(meta.providerType)
			if err != nil {
				return AppSettings{}, err
			}
			if !slices.Contains(def.Info.Locations, loc.Location.Kind) {
				return AppSettings{}, &fault.Error{
					Code:    fault.Validation,
					Message: "Default location type is not supported by this storage",
				}
			}
			prefs.CloudDefaultLocations[storageID] = *loc
		}
	}

	if err := ValidatePreferencesSize(prefs); err != nil {
		return AppSettings{}, &fault.Error{
			Code:    fault.Validation,
			Message: "Preferences exceed the allowed limits",
			Cause:   err,
		}
	}

	m.mu.RLock()
	if EqualPreferences(prefs, m.state.Preferences) {
		m.mu.RUnlock()
		return AppSettings{Preferences: prefs}, nil
	}
	nextState := CloneState(m.state)
	m.mu.RUnlock()
	nextState.Preferences = prefs

	if err := m.repo.Save(nextState); err != nil {
		return AppSettings{}, err
	}

	m.mu.Lock()
	m.state = nextState
	m.mu.Unlock()

	m.log(slog.LevelInfo, "App", "Application preferences updated")
	return AppSettings{Preferences: ClonePreferences(prefs)}, nil
}

// Create validates and persists a new storage connection.
func (m *Manager) Create(req CreateRequest) (StorageInfo, error) {
	cfg, err := m.registry.ValidateConfig(req.ProviderType, req.Config)
	if err != nil {
		return StorageInfo{}, err
	}
	secret, err := m.resolveClientSecret(req.ProviderType, req.ClientSecret)
	if err != nil {
		return StorageInfo{}, err
	}
	id, err := newStorageID()
	if err != nil {
		return StorageInfo{}, err
	}
	creds := map[string]string{}
	if secret != "" {
		creds["client_secret"] = secret
	}
	rec := Record{
		StorageID:    id,
		ProviderType: req.ProviderType,
		Name:         req.Name,
		Config:       cfg,
		Revision:     1,
		Credentials:  creds,
	}

	m.commitMu.Lock()
	defer m.commitMu.Unlock()

	m.mu.RLock()
	nextState := CloneState(m.state)
	m.mu.RUnlock()

	nextState.Connections[id] = rec
	nextState.ConnectionOrder = append(nextState.ConnectionOrder, id)

	if err := m.repo.Save(nextState); err != nil {
		return StorageInfo{}, err
	}

	m.mu.Lock()
	m.state = nextState
	info := rec.Info(m.busy[id])
	m.mu.Unlock()

	m.log(slog.LevelInfo, "Storage", "Storage connection created provider=%s storage_id=%s", rec.ProviderType, rec.StorageID)
	return info, nil
}

// Update modifies a connection's name, config, and/or client secret.
// Name-only updates keep revision, credentials, auth, and drivers intact.
func (m *Manager) Update(storageID string, req UpdateRequest) (StorageInfo, error) {
	m.commitMu.Lock()
	defer m.commitMu.Unlock()

	m.mu.RLock()
	before, ok := m.state.Connections[storageID]
	busy := m.busy[storageID]
	if ok {
		before = CloneRecord(before)
	}
	m.mu.RUnlock()

	if !ok {
		if req.ExpectedRevision != nil {
			return StorageInfo{}, &fault.Error{
				Code:    fault.StorageChanged,
				Message: "Storage changed while choosing a directory",
			}
		}
		return StorageInfo{}, notFoundError()
	}
	if req.ExpectedRevision != nil && before.Revision != *req.ExpectedRevision {
		return StorageInfo{}, &fault.Error{
			Code:    fault.StorageChanged,
			Message: "Storage changed while choosing a directory",
		}
	}
	if busy {
		return StorageInfo{}, storageBusyError()
	}

	newConfig := before.Config
	if req.Config != nil {
		validated, err := m.registry.ValidateConfig(before.ProviderType, req.Config)
		if err != nil {
			return StorageInfo{}, err
		}
		newConfig = validated
	}

	newSecret, err := m.resolveClientSecret(before.ProviderType, req.ClientSecret)
	if err != nil {
		return StorageInfo{}, err
	}
	existingSecret := before.Credentials["client_secret"]
	if req.ClientSecret == nil {
		newSecret = existingSecret
	}

	changed := !reflect.DeepEqual(newConfig, before.Config) || newSecret != existingSecret
	newName := before.Name
	if req.Name != nil {
		newName = *req.Name
	}
	if !changed && newName == before.Name {
		return before.Info(false), nil
	}

	// Atomically re-check busy and reserve mutation before persisting so no
	// AcquireExecution can observe the old revision mid-save.
	commitDone, nextState, err := m.beginConnectionCommit(storageID, true, func(st *State, cur Record) error {
		cur.Name = newName
		cur.Config = newConfig
		if changed {
			cur.Revision++
			if newSecret != "" {
				cur.Credentials = map[string]string{"client_secret": newSecret}
			} else {
				cur.Credentials = map[string]string{}
			}
		}
		st.Connections[storageID] = cur
		pruneMismatchedCloudDefault(st, storageID, &cur)
		return nil
	})
	if err != nil {
		return StorageInfo{}, err
	}

	committed := false
	defer func() {
		if !committed {
			m.abortConnectionCommit(storageID, commitDone)
		}
	}()

	if err := m.repo.Save(nextState); err != nil {
		return StorageInfo{}, err
	}

	var driverToClose *driverEntry
	m.mu.Lock()
	m.state = nextState
	rec := nextState.Connections[storageID]
	if changed {
		delete(m.auths, storageID)
		driverToClose = m.retireDriverLocked(storageID)
	}
	info := rec.Info(m.busy[storageID])
	m.finishCommitLocked(storageID, false, commitDone)
	committed = true
	m.mu.Unlock()

	if changed {
		m.cache.InvalidateConnection(storageID)
		if driverToClose != nil {
			m.closeDriverEntry(driverToClose)
		}
	}

	m.log(slog.LevelInfo, "Storage", "Storage connection updated provider=%s revision=%d storage_id=%s", rec.ProviderType, rec.Revision, rec.StorageID)
	return info, nil
}

// Delete removes a non-default storage connection, its credentials, and any default location.
func (m *Manager) Delete(storageID string) error {
	m.commitMu.Lock()
	defer m.commitMu.Unlock()

	var providerType string
	commitDone, nextState, err := m.beginConnectionCommit(storageID, true, func(st *State, cur Record) error {
		if cur.StorageID == m.defaultConnection.StorageID {
			return &fault.Error{
				Code:    fault.Validation,
				Message: "The default storage connection cannot be deleted",
				Details: map[string]any{"reason": "DEFAULT_CONNECTION_DELETE_FORBIDDEN", "params": map[string]any{}},
			}
		}
		providerType = cur.ProviderType
		delete(st.Connections, storageID)
		st.ConnectionOrder = removeString(st.ConnectionOrder, storageID)
		pruneMismatchedCloudDefault(st, storageID, nil)
		return nil
	})
	if err != nil {
		return err
	}

	committed := false
	defer func() {
		if !committed {
			m.abortConnectionCommit(storageID, commitDone)
		}
	}()

	if err := m.repo.Save(nextState); err != nil {
		return err
	}

	m.mu.Lock()
	m.state = nextState
	delete(m.auths, storageID)
	driverToClose := m.retireDriverLocked(storageID)
	m.finishCommitLocked(storageID, false, commitDone)
	committed = true
	m.mu.Unlock()

	m.cache.InvalidateConnection(storageID)
	if driverToClose != nil {
		m.closeDriverEntry(driverToClose)
	}

	m.log(slog.LevelInfo, "Storage", "Storage connection deleted provider=%s storage_id=%s", providerType, storageID)
	return nil
}

// Reset restores default preferences and default-local, removing all other connections,
// credentials, OAuth sessions, and cached drivers.
func (m *Manager) Reset() (AppSettings, error) {
	m.commitMu.Lock()
	defer m.commitMu.Unlock()

	cfg, err := m.registry.ValidateConfig(m.defaultConnection.ProviderType, m.defaultConnection.Config)
	if err != nil {
		return AppSettings{}, err
	}

	m.mu.Lock()
	if len(m.busy) > 0 {
		m.mu.Unlock()
		return AppSettings{}, &fault.Error{
			Code:    fault.StorageBusy,
			Message: "A storage is executing a rename; finish it before resetting",
		}
	}
	existingDefault, ok := m.state.Connections[m.defaultConnection.StorageID]
	if !ok {
		m.mu.Unlock()
		return AppSettings{}, notFoundError()
	}
	restored := CloneRecord(m.defaultConnection)
	restored.Config = cfg
	restored.Revision = existingDefault.Revision + 1
	restored.Credentials = map[string]string{}

	nextState := State{
		SchemaVersion:   StateSchemaVersion,
		Preferences:     DefaultPreferences(),
		Connections:     map[string]Record{restored.StorageID: restored},
		ConnectionOrder: []string{restored.StorageID},
	}

	commitDone := make(chan struct{})
	m.resetting = true
	m.commitDone = commitDone
	m.mu.Unlock()

	committed := false
	defer func() {
		if !committed {
			m.mu.Lock()
			m.finishCommitLocked("", true, commitDone)
			m.mu.Unlock()
		}
	}()

	if err := m.repo.Save(nextState); err != nil {
		return AppSettings{}, err
	}

	var driversToClose []*driverEntry
	m.mu.Lock()
	m.state = nextState
	clear(m.authSessions)
	clear(m.auths)
	for id := range m.drivers {
		if entry := m.retireDriverLocked(id); entry != nil {
			driversToClose = append(driversToClose, entry)
		}
	}
	m.finishCommitLocked("", true, commitDone)
	committed = true
	m.mu.Unlock()

	m.cache.InvalidateAll()
	if m.onReset != nil {
		m.onReset()
	}
	for _, entry := range driversToClose {
		m.closeDriverEntry(entry)
	}

	m.log(slog.LevelInfo, "Storage", "Application settings reset")
	return AppSettings{Preferences: ClonePreferences(nextState.Preferences)}, nil
}

func (m *Manager) resolveClientSecret(providerType string, secret *string) (string, error) {
	if secret == nil {
		return "", nil
	}
	def, err := m.registry.Definition(providerType)
	if err != nil {
		return "", err
	}
	if !def.AcceptsClientSecret {
		return "", &fault.Error{
			Code:    fault.Validation,
			Message: "This storage does not accept an OAuth client secret",
		}
	}
	return *secret, nil
}

func removeString(items []string, target string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item != target {
			out = append(out, item)
		}
	}
	return out
}
