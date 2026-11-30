package cloud

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const pendingAuthTTL = 10 * time.Minute

// AccountProfile holds verified provider account identity returned during OAuth completion.
type AccountProfile struct {
	ID          string
	DisplayName *string
	Email       *string
}

// OAuthServiceConfig configures a shared OAuth 2.0 PKCE AuthService for a cloud provider.
type OAuthServiceConfig struct {
	ProviderType        string
	RedirectURI         string
	AuthorizeURL        string
	TokenURL            string
	Scopes              []string
	AuthURLParams       []oauth2.AuthCodeOption
	ExchangeParams      []oauth2.AuthCodeOption
	TokenEndpoint       OAuthTokenEndpoint
	LoadProfile         func(ctx context.Context, httpClient *http.Client, accessToken string) (AccountProfile, error)
	Persist             storage.AuthPersistFunc
	Guard               storage.AuthGuardFunc
	HTTPClient          *http.Client
	Timeout             time.Duration
	Clock               Clock
	Logger              *logging.Logger
	RequireClientSecret bool
	RequiredScope       string
	MissingCredsMsg     string
	InvalidStateMsg     string
	NotConnectedMsg     string
	MissingScopeMsg     string
	StorageChangedMsg   string
	RefreshChangedMsg   string
	FinishingMsg        string
}

type pendingAuth struct {
	state        string
	codeVerifier string
	expiresAt    time.Time
	redirectURI  string
	generation   uint64
}

// OAuthService implements storage.AuthService with single-slot PKCE state,
// generation-fenced commits, atomic persistence before memory publication,
// and single-flight access token refresh.
type OAuthService struct {
	cfg        OAuthServiceConfig
	httpClient *http.Client
	clock      Clock

	// Lock hierarchy: refreshMu -> commitMu -> mu.
	// Network requests must run strictly outside commitMu and mu.
	refreshMu sync.Mutex
	commitMu  sync.Mutex

	mu                 sync.Mutex
	generation         uint64
	finishing          uint64
	clientID           string
	clientSecret       string
	tokens             *TokenSet
	accountID          string
	accountDisplayName *string
	accountEmail       *string
	pending            *pendingAuth
}

// NewOAuthService constructs an OAuthService initialized from persisted key-value state.
func NewOAuthService(cfg OAuthServiceConfig, initialState map[string]string) *OAuthService {
	clk := defaultClock(cfg.Clock)
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultAuthTimeout
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = NewHTTPClient(timeout)
	}
	cfg.Scopes = slices.Clone(cfg.Scopes)
	cfg.AuthURLParams = slices.Clone(cfg.AuthURLParams)
	cfg.ExchangeParams = slices.Clone(cfg.ExchangeParams)
	if cfg.MissingCredsMsg == "" {
		cfg.MissingCredsMsg = "Configure OAuth credentials first"
	}
	if cfg.InvalidStateMsg == "" {
		cfg.InvalidStateMsg = "Authorization state is invalid or expired"
	}
	if cfg.NotConnectedMsg == "" {
		cfg.NotConnectedMsg = "Account is not connected"
	}
	if cfg.MissingScopeMsg == "" {
		cfg.MissingScopeMsg = "Required OAuth scope was not granted"
	}
	if cfg.StorageChangedMsg == "" {
		cfg.StorageChangedMsg = "Storage changed during authorization"
	}
	if cfg.RefreshChangedMsg == "" {
		cfg.RefreshChangedMsg = cfg.StorageChangedMsg
	}

	svc := &OAuthService{
		cfg:        cfg,
		httpClient: httpClient,
		clock:      clk,
	}
	svc.loadInitialState(initialState)
	return svc
}

// InitialAuthState builds the initial key-value auth state map from a persisted storage.Record.
func InitialAuthState(record storage.Record) map[string]string {
	state := make(map[string]string, len(record.Credentials)+1)
	maps.Copy(state, record.Credentials)
	if cid, ok := record.Config["client_id"].(string); ok && cid != "" {
		state["client_id"] = cid
	}
	return state
}

func (a *OAuthService) loadInitialState(payload map[string]string) {
	a.clientID = payload["client_id"]
	if a.cfg.RequireClientSecret {
		a.clientSecret = payload["client_secret"]
	}
	refreshToken := payload["refresh_token"]
	if a.hasClientCredentials(a.clientID, a.clientSecret) && refreshToken != "" {
		// Access tokens are never persisted; an expired placeholder triggers refresh on first use.
		scope := payload["scope"]
		a.tokens = &TokenSet{
			AccessToken:  "",
			RefreshToken: refreshToken,
			ExpiresAt:    a.clock.Now(),
			Scope:        scope,
			ScopePresent: scope != "",
		}
		a.accountID = payload["account_id"]
		if v, ok := payload["account_display_name"]; ok {
			copyVal := v
			a.accountDisplayName = &copyVal
		}
		if v, ok := payload["account_email"]; ok {
			copyVal := v
			a.accountEmail = &copyVal
		}
	}
}

func (a *OAuthService) hasClientCredentials(clientID, clientSecret string) bool {
	if a.cfg.RequireClientSecret {
		return clientID != "" && clientSecret != ""
	}
	return clientID != ""
}

func (a *OAuthService) oauthConfig(clientID, clientSecret, redirectURI string) *oauth2.Config {
	return NewOAuthConfig(clientID, clientSecret, redirectURI, a.cfg.AuthorizeURL, a.cfg.TokenURL, a.cfg.Scopes)
}

func (a *OAuthService) log(level slog.Level, format string, args ...any) {
	if a.cfg.Logger != nil {
		a.cfg.Logger.Printf(level, "Auth", format, args...)
	}
}

func (a *OAuthService) checkGuard() error {
	if a.cfg.Guard != nil {
		return a.cfg.Guard()
	}
	return nil
}

func (a *OAuthService) checkGeneration(expected uint64, message string) error {
	a.mu.Lock()
	cur := a.generation
	a.mu.Unlock()
	if cur != expected {
		return &fault.Error{
			Code:    fault.StorageChanged,
			Message: message,
		}
	}
	return nil
}

func (a *OAuthService) persistCleared(clientID, clientSecret string, requireMutable bool) error {
	if a.cfg.Persist == nil {
		return nil
	}
	opts := storage.AuthPersistOptions{RequireMutable: requireMutable}
	if a.cfg.RequireClientSecret {
		return a.cfg.Persist(configMap(clientID), secretOnlyCredentials(clientSecret), opts)
	}
	if clientID == "" {
		return nil
	}
	return a.cfg.Persist(map[string]any{"client_id": clientID}, map[string]string{}, opts)
}

func (a *OAuthService) clearSessionLocked() {
	a.generation++
	a.finishing = 0
	a.pending = nil
	a.tokens = nil
	a.accountID = ""
	a.accountDisplayName = nil
	a.accountEmail = nil
}

// Status returns the currently committed authorization status without making network calls.
func (a *OAuthService) Status() storage.AuthorizationStatus {
	a.mu.Lock()
	defer a.mu.Unlock()

	var accountID *string
	if a.accountID != "" {
		id := a.accountID
		accountID = &id
	}
	connected := a.tokens != nil && (a.cfg.FinishingMsg == "" || a.finishing == 0)
	return storage.AuthorizationStatus{
		Configured:         a.hasClientCredentials(a.clientID, a.clientSecret),
		Connected:          connected,
		AccountID:          accountID,
		AccountDisplayName: storage.ClonePtr(a.accountDisplayName),
		AccountEmail:       storage.ClonePtr(a.accountEmail),
	}
}

// Disconnect removes saved account authorization while preserving configured client credentials.
func (a *OAuthService) Disconnect() error {
	a.commitMu.Lock()
	defer a.commitMu.Unlock()
	if err := a.checkGuard(); err != nil {
		return err
	}

	a.mu.Lock()
	clientID := a.clientID
	clientSecret := a.clientSecret
	a.mu.Unlock()

	if err := a.persistCleared(clientID, clientSecret, true); err != nil {
		// Failed persistence preserves the last committed session in memory.
		return err
	}

	a.mu.Lock()
	a.clearSessionLocked()
	a.mu.Unlock()
	return nil
}

// StartAuthorization creates a new single-slot PKCE OAuth authorization flow.
func (a *OAuthService) StartAuthorization(redirectURI string) (storage.AuthorizationStart, error) {
	a.mu.Lock()
	clientID := a.clientID
	clientSecret := a.clientSecret
	a.mu.Unlock()
	if !a.hasClientCredentials(clientID, clientSecret) {
		return storage.AuthorizationStart{}, a.missingCredsError()
	}

	state, err := GenerateState()
	if err != nil {
		return storage.AuthorizationStart{}, err
	}
	verifier := oauth2.GenerateVerifier()
	effectiveRedirect := redirectURI
	if effectiveRedirect == "" {
		effectiveRedirect = a.cfg.RedirectURI
	}

	a.commitMu.Lock()
	defer a.commitMu.Unlock()
	// Keep the committed account until the replacement authorization is accepted.
	if err := a.checkGuard(); err != nil {
		return storage.AuthorizationStart{}, err
	}
	a.mu.Lock()
	a.generation++
	a.finishing = 0
	a.pending = &pendingAuth{
		state:        state,
		codeVerifier: verifier,
		expiresAt:    a.clock.Now().Add(pendingAuthTTL),
		redirectURI:  effectiveRedirect,
		generation:   a.generation,
	}
	a.mu.Unlock()

	authOpts := make([]oauth2.AuthCodeOption, 0, 1+len(a.cfg.AuthURLParams))
	authOpts = append(authOpts, oauth2.S256ChallengeOption(verifier))
	authOpts = append(authOpts, a.cfg.AuthURLParams...)
	authURL := a.oauthConfig(clientID, clientSecret, effectiveRedirect).AuthCodeURL(state, authOpts...)
	return storage.AuthorizationStart{
		AuthorizationURL: authURL,
		State:            state,
	}, nil
}

// FinishAuthorization exchanges the authorization code, verifies optional scope and
// provider account identity, and atomically persists credentials before publishing.
func (a *OAuthService) FinishAuthorization(ctx context.Context, code, state string) error {
	if err := a.checkGuard(); err != nil {
		return err
	}

	now := a.clock.Now()
	a.mu.Lock()
	pending := a.pending
	if pending != nil && !pending.expiresAt.After(now) {
		a.pending = nil
		pending = nil
	}
	if pending == nil || pending.state != state {
		a.mu.Unlock()
		return &fault.Error{
			Code:    fault.Authentication,
			Message: a.cfg.InvalidStateMsg,
		}
	}
	a.pending = nil
	clientID := a.clientID
	clientSecret := a.clientSecret
	if a.cfg.FinishingMsg != "" {
		a.finishing = pending.generation
	}
	a.mu.Unlock()

	if a.cfg.FinishingMsg != "" {
		defer func() {
			a.mu.Lock()
			if a.finishing == pending.generation {
				a.finishing = 0
			}
			a.mu.Unlock()
		}()
	}

	if !a.hasClientCredentials(clientID, clientSecret) {
		return a.missingCredsError()
	}

	tokenSet, err := ExchangeCode(
		ctx,
		a.httpClient,
		a.oauthConfig(clientID, clientSecret, pending.redirectURI),
		code,
		pending.codeVerifier,
		a.cfg.TokenEndpoint,
		a.clock.Now(),
		a.cfg.ExchangeParams...,
	)
	if err != nil {
		return err
	}
	if err := a.checkGeneration(pending.generation, a.cfg.StorageChangedMsg); err != nil {
		return err
	}
	if err := a.checkGuard(); err != nil {
		return err
	}
	if a.cfg.RequiredScope != "" && (!tokenSet.ScopePresent || !hasScope(tokenSet.Scope, a.cfg.RequiredScope)) {
		return a.missingScopeError()
	}
	if a.cfg.LoadProfile == nil {
		return &fault.Error{
			Code:    fault.Provider,
			Message: "Account profile loader is unavailable",
			Details: map[string]any{"provider_type": a.cfg.ProviderType},
		}
	}

	profile, err := a.cfg.LoadProfile(ctx, a.httpClient, tokenSet.AccessToken)
	if err != nil {
		return err
	}

	a.commitMu.Lock()
	defer a.commitMu.Unlock()
	if err := a.checkGeneration(pending.generation, a.cfg.StorageChangedMsg); err != nil {
		return err
	}
	if err := a.checkGuard(); err != nil {
		return err
	}

	var scope string
	if a.cfg.RequiredScope != "" {
		scope = a.cfg.RequiredScope
		tokenSet.Scope = scope
		tokenSet.ScopePresent = true
	}
	displayName := storage.ClonePtr(profile.DisplayName)
	email := storage.ClonePtr(profile.Email)
	creds := buildCredentials(clientSecret, tokenSet.RefreshToken, scope, profile.ID, displayName, email)
	if a.cfg.Persist != nil {
		if err := a.cfg.Persist(configMap(clientID), creds, storage.AuthPersistOptions{RequireMutable: true}); err != nil {
			return err
		}
	}

	a.mu.Lock()
	a.generation++ // A refresh of previous credentials can no longer commit or clear this login.
	a.tokens = &tokenSet
	a.accountID = profile.ID
	a.accountDisplayName = displayName
	a.accountEmail = email
	a.finishing = 0
	a.mu.Unlock()
	return nil
}

// AccessToken returns a valid access token, refreshing once across concurrent callers when needed.
func (a *OAuthService) AccessToken(ctx context.Context, forceRefresh bool) (string, error) {
	a.mu.Lock()
	if a.cfg.FinishingMsg != "" && a.finishing != 0 {
		a.mu.Unlock()
		return "", &fault.Error{
			Code:    fault.Authentication,
			Message: a.cfg.FinishingMsg,
		}
	}
	if a.tokens == nil {
		a.mu.Unlock()
		return "", a.notConnectedError()
	}
	prevSession := a.tokens
	if !forceRefresh && !prevSession.ExpiresSoon(a.clock.Now(), DefaultRefreshSkew) {
		token := prevSession.AccessToken
		a.mu.Unlock()
		return token, nil
	}
	a.mu.Unlock()

	// Concurrent callers share a single refresh so rotating refresh tokens are not replayed.
	a.refreshMu.Lock()
	defer a.refreshMu.Unlock()

	a.mu.Lock()
	if a.cfg.FinishingMsg != "" && a.finishing != 0 {
		a.mu.Unlock()
		return "", &fault.Error{
			Code:    fault.Authentication,
			Message: a.cfg.FinishingMsg,
		}
	}
	if a.tokens == nil {
		a.mu.Unlock()
		return "", a.notConnectedError()
	}
	if a.tokens != prevSession {
		token := a.tokens.AccessToken
		a.mu.Unlock()
		return token, nil
	}
	if !forceRefresh && !a.tokens.ExpiresSoon(a.clock.Now(), DefaultRefreshSkew) {
		token := a.tokens.AccessToken
		a.mu.Unlock()
		return token, nil
	}
	clientID := a.clientID
	clientSecret := a.clientSecret
	gen := a.generation
	prevRefresh := a.tokens.RefreshToken
	prevScope := a.tokens.Scope
	accountID := a.accountID
	displayName := storage.ClonePtr(a.accountDisplayName)
	email := storage.ClonePtr(a.accountEmail)
	a.mu.Unlock()

	if !a.hasClientCredentials(clientID, clientSecret) {
		return "", a.missingCredsError()
	}
	return a.refreshAccessToken(ctx, gen, clientID, clientSecret, prevRefresh, prevScope, accountID, displayName, email)
}

func (a *OAuthService) refreshAccessToken(
	ctx context.Context,
	gen uint64,
	clientID string,
	clientSecret string,
	prevRefresh string,
	prevScope string,
	accountID string,
	displayName *string,
	email *string,
) (string, error) {
	a.log(slog.LevelDebug, "Refreshing provider authorization provider=%s", a.cfg.ProviderType)

	tokenSet, err := RefreshToken(
		ctx,
		a.httpClient,
		a.oauthConfig(clientID, clientSecret, a.cfg.RedirectURI),
		prevRefresh,
		a.cfg.TokenEndpoint,
		a.clock.Now(),
	)
	if err == nil && a.cfg.RequiredScope != "" {
		effectiveScope := prevScope
		if tokenSet.ScopePresent {
			effectiveScope = tokenSet.Scope
		}
		if !hasScope(effectiveScope, a.cfg.RequiredScope) {
			err = a.missingScopeError()
		}
	}
	if err != nil {
		var fe *fault.Error
		if errors.As(err, &fe) && fe.Code == fault.Authentication {
			if expireErr := a.expireSession(gen, clientID, clientSecret); expireErr != nil {
				return "", expireErr
			}
		}
		return "", err
	}

	a.commitMu.Lock()
	defer a.commitMu.Unlock()
	if err := a.checkGeneration(gen, a.cfg.RefreshChangedMsg); err != nil {
		return "", err
	}

	var scope string
	if a.cfg.RequiredScope != "" {
		scope = a.cfg.RequiredScope
		tokenSet.Scope = scope
		tokenSet.ScopePresent = true
	}
	creds := buildCredentials(clientSecret, tokenSet.RefreshToken, scope, accountID, displayName, email)
	if a.cfg.Persist != nil {
		// Token refresh rotation may happen during an active rename; do not require idle state.
		if err := a.cfg.Persist(configMap(clientID), creds, storage.AuthPersistOptions{RequireMutable: false}); err != nil {
			return "", err
		}
	}

	a.mu.Lock()
	a.tokens = &tokenSet
	a.mu.Unlock()

	a.log(slog.LevelDebug, "Provider authorization refreshed provider=%s", a.cfg.ProviderType)
	return tokenSet.AccessToken, nil
}

func (a *OAuthService) expireSession(gen uint64, clientID, clientSecret string) error {
	// Revocation may be detected during execution; invalidate the connection without requiring idle state.
	a.commitMu.Lock()
	defer a.commitMu.Unlock()
	if err := a.checkGeneration(gen, a.cfg.RefreshChangedMsg); err != nil {
		return err
	}
	if err := a.persistCleared(clientID, clientSecret, false); err != nil {
		return err
	}

	a.mu.Lock()
	a.clearSessionLocked()
	a.mu.Unlock()
	return nil
}

func (a *OAuthService) missingCredsError() error {
	return &fault.Error{
		Code:    fault.Validation,
		Message: a.cfg.MissingCredsMsg,
	}
}

func (a *OAuthService) missingScopeError() error {
	return &fault.Error{
		Code:    fault.Authentication,
		Message: a.cfg.MissingScopeMsg,
	}
}

func (a *OAuthService) notConnectedError() error {
	return &fault.Error{
		Code:    fault.Authentication,
		Message: a.cfg.NotConnectedMsg,
		Details: map[string]any{"reason": "ACCOUNT_NOT_CONNECTED", "params": map[string]any{}},
	}
}

func hasScope(scope, required string) bool {
	return slices.Contains(strings.Fields(scope), required)
}

func configMap(clientID string) map[string]any {
	if clientID == "" {
		return map[string]any{"client_id": nil}
	}
	return map[string]any{"client_id": clientID}
}

func secretOnlyCredentials(clientSecret string) map[string]string {
	if clientSecret == "" {
		return map[string]string{}
	}
	return map[string]string{"client_secret": clientSecret}
}

func buildCredentials(clientSecret, refreshToken, scope, accountID string, displayName, email *string) map[string]string {
	creds := secretOnlyCredentials(clientSecret)
	if refreshToken != "" {
		creds["refresh_token"] = refreshToken
	}
	if scope != "" {
		creds["scope"] = scope
	}
	if accountID != "" {
		creds["account_id"] = accountID
	}
	if displayName != nil {
		creds["account_display_name"] = *displayName
	}
	if email != nil {
		creds["account_email"] = *email
	}
	return creds
}

// compile-time interface assertion.
var _ storage.AuthService = (*OAuthService)(nil)
