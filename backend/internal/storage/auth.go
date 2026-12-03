package storage

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"sync"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

type authEntry struct {
	id      uint64
	svc     AuthService
	startMu sync.Mutex // Keeps provider state creation and manager session registration in order.
}

type authSession struct {
	storageID string
	revision  int
	authID    uint64
	expiresAt time.Time
}

// Auth returns the active AuthService for a connection, creating it lazily if needed.
func (m *Manager) Auth(storageID string, required bool) (AuthService, error) {
	entry, err := m.authEntry(storageID, required, false)
	if err != nil || entry == nil {
		return nil, err
	}
	return entry.svc, nil
}

func (m *Manager) authEntry(storageID string, required, requireMutable bool) (*authEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rec, ok := m.state.Connections[storageID]
	if !ok {
		return nil, notFoundError()
	}
	if requireMutable && m.busy[storageID] {
		return nil, storageBusyError()
	}
	def, err := m.registry.Definition(rec.ProviderType)
	if err != nil {
		return nil, err
	}
	if def.AuthFactory == nil {
		if required {
			if !def.Info.BrowserAuth {
				return nil, &fault.Error{
					Code:    fault.Validation,
					Message: "This storage does not use browser authentication",
				}
			}
			return nil, &fault.Error{
				Code:    fault.Provider,
				Message: fmt.Sprintf("Storage authentication is not available for provider %q", rec.ProviderType),
				Details: map[string]any{"provider_type": rec.ProviderType},
			}
		}
		return nil, nil
	}
	if existing, exists := m.auths[storageID]; exists {
		return existing, nil
	}

	m.authSeq++
	authID := m.authSeq
	guard := func() error {
		return m.checkAuthGuard(storageID, authID)
	}
	persist := func(config map[string]any, credentials map[string]string, opts AuthPersistOptions) error {
		return m.persistAuthFor(storageID, authID, config, credentials, opts)
	}
	svc, err := def.AuthFactory(CloneRecord(rec), persist, guard)
	if err != nil {
		return nil, err
	}
	entry := &authEntry{id: authID, svc: svc}
	m.auths[storageID] = entry
	return entry, nil
}

func (m *Manager) checkAuthGuard(storageID string, authID uint64) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cur, ok := m.auths[storageID]
	if !ok || cur.id != authID {
		return &fault.Error{
			Code:    fault.StorageChanged,
			Message: "Authorization belongs to an old storage configuration",
		}
	}
	if m.busy[storageID] {
		return storageBusyError()
	}
	return nil
}

// PersistAuth updates a connection's config and credentials directly (for auth providers and tests).
func (m *Manager) PersistAuth(storageID string, config map[string]any, credentials map[string]string, opts AuthPersistOptions) error {
	return m.persistAuthInternal(storageID, 0, false, config, credentials, opts)
}

func (m *Manager) persistAuthFor(storageID string, authID uint64, config map[string]any, credentials map[string]string, opts AuthPersistOptions) error {
	return m.persistAuthInternal(storageID, authID, true, config, credentials, opts)
}

func (m *Manager) persistAuthInternal(
	storageID string,
	authID uint64,
	checkAuthID bool,
	config map[string]any,
	credentials map[string]string,
	opts AuthPersistOptions,
) error {
	m.commitMu.Lock()
	defer m.commitMu.Unlock()

	m.mu.RLock()
	if checkAuthID {
		cur, ok := m.auths[storageID]
		if !ok || cur.id != authID {
			m.mu.RUnlock()
			return &fault.Error{
				Code:    fault.StorageChanged,
				Message: "Authorization belongs to an old storage configuration",
			}
		}
	}
	before, ok := m.state.Connections[storageID]
	if !ok {
		m.mu.RUnlock()
		return notFoundError()
	}
	providerType := before.ProviderType
	m.mu.RUnlock()

	validatedConfig, err := m.registry.ValidateConfig(providerType, config)
	if err != nil {
		return err
	}

	var changed bool
	commitDone, nextState, err := m.beginConnectionCommit(storageID, opts.RequireMutable, func(st *State, cur Record) error {
		newCreds := CloneCredentials(credentials)
		newAccountID := newCreds["account_id"]
		if newAccountID != "" && newAccountID != cur.Credentials["account_id"] {
			for _, other := range st.Connections {
				if other.StorageID != storageID &&
					other.ProviderType == cur.ProviderType &&
					other.Credentials["account_id"] == newAccountID {
					return &fault.Error{
						Code:    fault.AccountAlreadyConnected,
						Message: fmt.Sprintf("This account is already connected to %q. Use the existing connection.", other.Name),
						Details: map[string]any{
							"storage_id":   other.StorageID,
							"storage_name": other.Name,
						},
					}
				}
			}
		}

		// Refresh-token rotation keeps the same account identity and revision.
		changed = !reflect.DeepEqual(validatedConfig, cur.Config) ||
			newCreds["account_id"] != cur.Credentials["account_id"] ||
			newCreds["client_secret"] != cur.Credentials["client_secret"] ||
			(newCreds["refresh_token"] != "") != (cur.Credentials["refresh_token"] != "")
		cur.Config = validatedConfig
		cur.Credentials = newCreds
		if changed {
			cur.Revision++
		}

		st.Connections[storageID] = cur
		pruneMismatchedCloudDefault(st, storageID, &cur)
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

	var driverToClose *driverEntry
	m.mu.Lock()
	m.state = nextState
	if changed {
		driverToClose = m.retireDriverLocked(storageID)
	}
	m.finishCommitLocked(storageID, false, commitDone)
	committed = true
	m.mu.Unlock()

	if changed {
		m.cache.InvalidateConnection(storageID)
		if driverToClose != nil {
			m.closeDriverEntry(driverToClose)
		}
	}
	return nil
}

// StartAuthorization begins a one-time OAuth session bound to the current connection revision.
func (m *Manager) StartAuthorization(storageID, redirectURI string) (AuthorizationStart, error) {
	entry, err := m.authEntry(storageID, true, true)
	if err != nil {
		return AuthorizationStart{}, err
	}
	entry.startMu.Lock()
	defer entry.startMu.Unlock()

	result, err := entry.svc.StartAuthorization(redirectURI)
	if err != nil {
		return AuthorizationStart{}, err
	}

	now := m.now()
	m.mu.Lock()
	curRec, ok := m.state.Connections[storageID]
	curAuth := m.auths[storageID]
	if !ok || curAuth != entry {
		m.mu.Unlock()
		return AuthorizationStart{}, &fault.Error{
			Code:    fault.StorageChanged,
			Message: "Storage changed during authorization",
		}
	}
	if m.busy[storageID] {
		m.mu.Unlock()
		return AuthorizationStart{}, storageBusyError()
	}
	maps.DeleteFunc(m.authSessions, func(_ string, sess authSession) bool {
		return sess.storageID == storageID || !sess.expiresAt.After(now)
	})
	m.authSessions[result.State] = authSession{
		storageID: storageID,
		revision:  curRec.Revision,
		authID:    entry.id,
		expiresAt: now.Add(10 * time.Minute),
	}
	m.mu.Unlock()

	m.log(slog.LevelInfo, "Auth", "Storage authorization started storage_id=%s", storageID)
	return result, nil
}

// FinishAuthorization consumes a one-time OAuth state and delegates token exchange outside locks.
func (m *Manager) FinishAuthorization(ctx context.Context, code, state, oauthError string) (string, error) {
	now := m.now()

	m.mu.Lock()
	session, ok := m.authSessions[state]
	delete(m.authSessions, state)
	if !ok || !session.expiresAt.After(now) || oauthError != "" || code == "" {
		m.mu.Unlock()
		return "", &fault.Error{
			Code:    fault.Authentication,
			Message: "Authorization is invalid, expired or cancelled",
		}
	}
	rec, exists := m.state.Connections[session.storageID]
	if !exists || rec.Revision != session.revision {
		m.mu.Unlock()
		return session.storageID, &fault.Error{
			Code:    fault.StorageChanged,
			Message: "Storage changed during authorization",
		}
	}
	if m.busy[session.storageID] {
		m.mu.Unlock()
		return session.storageID, storageBusyError()
	}
	auth := m.auths[session.storageID]
	if auth == nil || auth.id != session.authID {
		m.mu.Unlock()
		return session.storageID, &fault.Error{
			Code:    fault.StorageChanged,
			Message: "Storage changed during authorization",
		}
	}
	m.mu.Unlock()

	if err := auth.svc.FinishAuthorization(ctx, code, state); err != nil {
		return session.storageID, err
	}
	return session.storageID, nil
}
