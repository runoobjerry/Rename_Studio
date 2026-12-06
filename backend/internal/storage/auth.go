package storage

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

const authSessionTTL = 10 * time.Minute

type authEntry struct {
	id          uint64
	generation  uint64 // Monotonic fence incremented on StartAuthorization, login commit, disconnect, or revocation.
	svc         AuthService
	tokenSource *ManagedTokenSource
}

type authSession struct {
	storageID    string
	revision     int
	authID       uint64
	generation   uint64
	codeVerifier string
	redirectURI  string
	expiresAt    time.Time
}

// ManagedTokenSource orchestrates token retrieval, single-flight refresh, disk persistence
// on refresh-token rotation, and revocation cleanup without allowing AuthService to call back
// into Manager.
//
// Lock ordering: refreshMu -> Manager.commitMu -> Manager.mu -> AuthService.mu.
type ManagedTokenSource struct {
	manager   *Manager
	storageID string
	authID    uint64
	svc       AuthService

	refreshMu sync.Mutex
}

// AccessToken returns a valid access token, coalescing concurrent refreshes into a single call.
func (s *ManagedTokenSource) AccessToken(ctx context.Context, forceRefresh bool) (string, error) {
	// Fast path: read valid cached access token directly from memory.
	snap, err := s.svc.TokenSnapshot()
	if err != nil {
		return "", err
	}
	if !forceRefresh && snap.Usable {
		return snap.AccessToken, nil
	}

	// Slow path: serialize refreshes so rotating refresh tokens are never replayed.
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()

	cur, err := s.svc.TokenSnapshot()
	if err != nil {
		return "", err
	}
	if cur.Version != snap.Version && cur.AccessToken != "" {
		return cur.AccessToken, nil
	}
	if !forceRefresh && cur.Usable {
		return cur.AccessToken, nil
	}

	generation, err := s.manager.authGeneration(s.storageID, s.authID)
	if err != nil {
		return "", err
	}

	tokens, err := s.svc.RefreshTokens(ctx, cur.RefreshToken, cur.Scope)
	if err != nil {
		if fe, ok := errors.AsType[*fault.Error](err); ok && fe.Code == fault.Authentication {
			if expireErr := s.manager.expireAuthorization(s.storageID, s.authID, generation); expireErr != nil {
				return "", expireErr
			}
		}
		return "", err
	}

	if err := s.manager.saveRefreshedToken(s.storageID, s.authID, generation, tokens); err != nil {
		return "", err
	}
	return tokens.AccessToken, nil
}

// AuthStatus returns the committed authorization status for a browser-auth connection.
func (m *Manager) AuthStatus(storageID string) (AuthorizationStatus, error) {
	entry, err := m.authEntry(storageID, true, false)
	if err != nil {
		return AuthorizationStatus{}, err
	}
	return entry.svc.Status(), nil
}

// TokenSource returns the managed TokenSource for a connection, or (nil, nil) if the provider
// does not use browser authentication.
func (m *Manager) TokenSource(storageID string) (TokenSource, error) {
	entry, err := m.authEntry(storageID, false, false)
	if err != nil || entry == nil {
		return nil, err
	}
	return entry.tokenSource, nil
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
			return nil, authUnsupportedError()
		}
		return nil, nil
	}
	if existing, exists := m.auths[storageID]; exists {
		return existing, nil
	}

	m.authSeq++
	authID := m.authSeq
	svc, err := def.AuthFactory(CloneRecord(rec))
	if err != nil {
		return nil, err
	}
	entry := &authEntry{
		id:  authID,
		svc: svc,
	}
	entry.tokenSource = &ManagedTokenSource{
		manager:   m,
		storageID: storageID,
		authID:    authID,
		svc:       svc,
	}
	m.auths[storageID] = entry
	return entry, nil
}

func (m *Manager) authGeneration(storageID string, authID uint64) (uint64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cur, ok := m.auths[storageID]
	if !ok || cur.id != authID {
		return 0, storageChangedDuringRefreshError()
	}
	return cur.generation, nil
}

// StartAuthorization generates a one-time OAuth state and PKCE verifier, builds the provider
// authorization URL, and records the session in Manager.
func (m *Manager) StartAuthorization(storageID, redirectURI string) (AuthorizationStart, error) {
	entry, err := m.authEntry(storageID, true, true)
	if err != nil {
		return AuthorizationStart{}, err
	}

	state := generateRandomToken()
	codeVerifier := generateRandomToken()
	authURL, err := entry.svc.BuildAuthorizationURL(redirectURI, state, codeVerifier)
	if err != nil {
		return AuthorizationStart{}, err
	}

	now := m.now()
	m.mu.Lock()
	curRec, ok := m.state.Connections[storageID]
	curAuth := m.auths[storageID]
	if !ok || curAuth != entry {
		m.mu.Unlock()
		return AuthorizationStart{}, storageChangedDuringAuthError()
	}
	if m.busy[storageID] {
		m.mu.Unlock()
		return AuthorizationStart{}, storageBusyError()
	}
	entry.generation++
	maps.DeleteFunc(m.authSessions, func(_ string, sess authSession) bool {
		return sess.storageID == storageID || !sess.expiresAt.After(now)
	})
	m.authSessions[state] = authSession{
		storageID:    storageID,
		revision:     curRec.Revision,
		authID:       entry.id,
		generation:   entry.generation,
		codeVerifier: codeVerifier,
		redirectURI:  redirectURI,
		expiresAt:    now.Add(authSessionTTL),
	}
	m.mu.Unlock()

	m.logInfo("Auth", "Storage authorization started storage_id=%s", storageID)
	return AuthorizationStart{
		AuthorizationURL: authURL,
		State:            state,
	}, nil
}

// FinishAuthorization consumes the one-time OAuth state, exchanges the code and loads the account
// profile without holding locks, then atomically verifies revision/uniqueness, persists settings.json,
// and applies the credentials in memory.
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
		return session.storageID, storageChangedDuringAuthError()
	}
	if m.busy[session.storageID] {
		m.mu.Unlock()
		return session.storageID, storageBusyError()
	}
	entry := m.auths[session.storageID]
	if entry == nil ||
		entry.id != session.authID ||
		entry.generation != session.generation {
		m.mu.Unlock()
		return session.storageID, storageChangedDuringAuthError()
	}
	m.mu.Unlock()

	// Network I/O runs strictly outside Manager locks.
	tokens, profile, err := entry.svc.ExchangeAndLoadProfile(ctx, code, session.codeVerifier, session.redirectURI)
	if err != nil {
		return session.storageID, err
	}

	if err := m.commitAuthorization(session, entry, tokens, profile); err != nil {
		return session.storageID, err
	}
	return session.storageID, nil
}

func (m *Manager) commitAuthorization(
	session authSession,
	entry *authEntry,
	tokens TokenSet,
	profile AccountProfile,
) error {
	m.commitMu.Lock()
	defer m.commitMu.Unlock()

	m.mu.RLock()
	_, connExists := m.state.Connections[session.storageID]
	m.mu.RUnlock()
	if !connExists {
		return storageChangedDuringAuthError()
	}

	var changed bool
	commitDone, nextState, err := m.beginConnectionCommit(session.storageID, true, func(st *State, cur Record) error {
		curAuth := m.auths[session.storageID]
		if curAuth == nil ||
			curAuth.id != session.authID ||
			curAuth.generation != session.generation ||
			cur.Revision != session.revision {
			return storageChangedDuringAuthError()
		}

		if profile.ID != "" && profile.ID != cur.Credentials["account_id"] {
			for _, other := range st.Connections {
				if other.StorageID != session.storageID &&
					other.ProviderType == cur.ProviderType &&
					other.Credentials["account_id"] == profile.ID {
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

		newCreds := buildAuthorizedCredentials(cur.Credentials, tokens, profile)
		changed = newCreds["account_id"] != cur.Credentials["account_id"] ||
			(newCreds["refresh_token"] != "") != (cur.Credentials["refresh_token"] != "")
		cur.Credentials = newCreds
		if changed {
			cur.Revision++
		}
		st.Connections[session.storageID] = cur
		pruneMismatchedCloudDefault(st, session.storageID, &cur)
		return nil
	})
	if err != nil {
		return err
	}

	committed := false
	defer func() {
		if !committed {
			m.abortConnectionCommit(session.storageID, commitDone)
		}
	}()

	if err := m.repo.Save(nextState); err != nil {
		return err
	}

	var driverToClose *driverEntry
	m.mu.Lock()
	m.state = nextState
	entry.generation++
	entry.svc.ApplyCredentials(tokens, profile)
	if changed {
		driverToClose = m.retireDriverLocked(session.storageID)
	}
	m.finishCommitLocked(session.storageID, false, commitDone)
	committed = true
	m.mu.Unlock()

	if changed {
		m.cache.InvalidateConnection(session.storageID)
		if driverToClose != nil {
			m.closeDriverEntry(driverToClose)
		}
	}
	return nil
}

// DisconnectAuthorization bumps the connection revision, clears persisted account credentials
// while preserving configured client credentials, and clears in-memory auth state.
func (m *Manager) DisconnectAuthorization(storageID string) error {
	m.commitMu.Lock()
	defer m.commitMu.Unlock()

	m.mu.RLock()
	before, ok := m.state.Connections[storageID]
	m.mu.RUnlock()
	if !ok {
		return notFoundError()
	}
	def, err := m.registry.Definition(before.ProviderType)
	if err != nil {
		return err
	}
	if def.AuthFactory == nil {
		return authUnsupportedError()
	}

	commitDone, nextState, err := m.beginConnectionCommit(storageID, true, func(st *State, cur Record) error {
		cur.Credentials = clearAccountCredentials(cur.Credentials)
		cur.Revision++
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
	maps.DeleteFunc(m.authSessions, func(_ string, sess authSession) bool {
		return sess.storageID == storageID
	})
	if entry := m.auths[storageID]; entry != nil {
		entry.generation++
		entry.svc.ClearCredentials()
	}
	driverToClose = m.retireDriverLocked(storageID)
	m.finishCommitLocked(storageID, false, commitDone)
	committed = true
	m.mu.Unlock()

	m.cache.InvalidateConnection(storageID)
	if driverToClose != nil {
		m.closeDriverEntry(driverToClose)
	}
	return nil
}

func (m *Manager) saveRefreshedToken(storageID string, authID, generation uint64, tokens TokenSet) error {
	m.commitMu.Lock()
	defer m.commitMu.Unlock()

	m.mu.Lock()
	curAuth, ok := m.auths[storageID]
	if !ok || curAuth.id != authID || curAuth.generation != generation {
		m.mu.Unlock()
		return storageChangedDuringRefreshError()
	}
	cur := m.state.Connections[storageID]
	needSave := cur.Credentials["refresh_token"] != tokens.RefreshToken ||
		cur.Credentials["scope"] != tokens.Scope
	if !needSave {
		curAuth.svc.ApplyTokens(tokens)
		m.mu.Unlock()
		return nil
	}

	nextState := CloneState(m.state)
	nextCreds := nextState.Connections[storageID].Credentials
	nextCreds["refresh_token"] = tokens.RefreshToken
	if tokens.Scope != "" {
		nextCreds["scope"] = tokens.Scope
	} else {
		delete(nextCreds, "scope")
	}
	m.mu.Unlock()

	if err := m.repo.Save(nextState); err != nil {
		return err
	}

	m.mu.Lock()
	m.state = nextState
	curAuth.svc.ApplyTokens(tokens)
	m.mu.Unlock()
	return nil
}

func (m *Manager) expireAuthorization(storageID string, authID, generation uint64) error {
	m.commitMu.Lock()
	defer m.commitMu.Unlock()

	m.mu.RLock()
	_, connExists := m.state.Connections[storageID]
	m.mu.RUnlock()
	if !connExists {
		return storageChangedDuringRefreshError()
	}

	var curAuth *authEntry
	commitDone, nextState, err := m.beginConnectionCommit(storageID, false, func(st *State, cur Record) error {
		entry, ok := m.auths[storageID]
		if !ok || entry.id != authID || entry.generation != generation {
			return storageChangedDuringRefreshError()
		}
		curAuth = entry
		cur.Credentials = clearAccountCredentials(cur.Credentials)
		cur.Revision++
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
	maps.DeleteFunc(m.authSessions, func(_ string, sess authSession) bool {
		return sess.storageID == storageID
	})
	curAuth.generation++
	curAuth.svc.ClearCredentials()
	driverToClose = m.retireDriverLocked(storageID)
	m.finishCommitLocked(storageID, false, commitDone)
	committed = true
	m.mu.Unlock()

	m.cache.InvalidateConnection(storageID)
	if driverToClose != nil {
		m.closeDriverEntry(driverToClose)
	}
	return nil
}

func buildAuthorizedCredentials(existing map[string]string, tokens TokenSet, profile AccountProfile) map[string]string {
	creds := clearAccountCredentials(existing)
	if tokens.RefreshToken != "" {
		creds["refresh_token"] = tokens.RefreshToken
	}
	if tokens.Scope != "" {
		creds["scope"] = tokens.Scope
	}
	if profile.ID != "" {
		creds["account_id"] = profile.ID
	}
	if profile.DisplayName != nil {
		creds["account_display_name"] = *profile.DisplayName
	}
	if profile.Email != nil {
		creds["account_email"] = *profile.Email
	}
	return creds
}

func clearAccountCredentials(existing map[string]string) map[string]string {
	creds := map[string]string{}
	if secret := existing["client_secret"]; secret != "" {
		creds["client_secret"] = secret
	}
	return creds
}

func generateRandomToken() string {
	var raw [32]byte
	_, _ = rand.Read(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

func authUnsupportedError() error {
	return &fault.Error{
		Code:    fault.Validation,
		Message: "This storage does not use browser authentication",
	}
}

func storageChangedDuringAuthError() error {
	return &fault.Error{
		Code:    fault.StorageChanged,
		Message: "Storage changed during authorization",
	}
}

func storageChangedDuringRefreshError() error {
	return &fault.Error{
		Code:    fault.StorageChanged,
		Message: "Storage changed during token refresh",
	}
}
