package cloud

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/oauth2"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

// AccountProfile aliases storage.AccountProfile for cloud provider profile loaders.
type AccountProfile = storage.AccountProfile

// OAuthServiceConfig configures a shared OAuth 2.0 PKCE protocol and token-cache
// component for a cloud provider.
type OAuthServiceConfig struct {
	ProviderType        string
	RedirectURI         string
	AuthorizeURL        string
	TokenURL            string
	Scopes              []string
	AuthURLParams       []oauth2.AuthCodeOption
	ExchangeParams      []oauth2.AuthCodeOption
	TokenEndpoint       OAuthTokenEndpoint
	ExchangeToken       func(ctx context.Context, httpClient *http.Client, clientID, clientSecret, code, codeVerifier, redirectURI string, now time.Time) (TokenSet, error)
	RefreshToken        func(ctx context.Context, httpClient *http.Client, clientID, clientSecret, refreshToken string, now time.Time) (TokenSet, error)
	LoadProfile         func(ctx context.Context, httpClient *http.Client, accessToken string) (AccountProfile, error)
	HTTPClient          *http.Client
	Timeout             time.Duration
	Clock               Clock
	Logger              *logging.Logger
	DisablePKCE         bool
	RequireClientSecret bool
	RequiredScope       string
	MissingCredsMsg     string
	NotConnectedMsg     string
	MissingScopeMsg     string
}

// OAuthService implements storage.AuthService as a lightweight OAuth 2.0 PKCE protocol
// client and in-memory token cache. State orchestration and persistence belong to storage.Manager;
// OAuthService never calls back into upper layers.
type OAuthService struct {
	cfg        OAuthServiceConfig
	httpClient *http.Client
	clock      Clock

	mu                 sync.Mutex
	tokenSeq           uint64
	clientID           string
	clientSecret       string
	tokens             *TokenSet
	accountID          string
	accountDisplayName *string
	accountEmail       *string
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
	cfg.MissingCredsMsg = cmp.Or(cfg.MissingCredsMsg, "Configure OAuth credentials first")
	cfg.NotConnectedMsg = cmp.Or(cfg.NotConnectedMsg, "Account is not connected")
	cfg.MissingScopeMsg = cmp.Or(cfg.MissingScopeMsg, "Required OAuth scope was not granted")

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
	st := parsePersistedAuthState(payload, a.cfg.RequireClientSecret)
	a.clientID = st.clientID
	a.clientSecret = st.clientSecret
	if a.hasClientCredentials(st.clientID, st.clientSecret) && st.refreshToken != "" {
		// Access tokens are never persisted; an expired placeholder triggers refresh on first use.
		a.tokens = &TokenSet{
			AccessToken:  "",
			RefreshToken: st.refreshToken,
			ExpiresAt:    a.clock.Now(),
			Scope:        st.scope,
			ScopePresent: st.scope != "",
		}
		a.accountID = st.accountID
		a.accountDisplayName = st.accountDisplayName
		a.accountEmail = st.accountEmail
	}
}

func (a *OAuthService) hasClientCredentials(clientID, clientSecret string) bool {
	if a.cfg.RequireClientSecret {
		return clientID != "" && clientSecret != ""
	}
	return clientID != ""
}

func (a *OAuthService) effectiveRedirectURI(redirectURI string) string {
	return cmp.Or(redirectURI, a.cfg.RedirectURI)
}

func (a *OAuthService) oauthConfig(clientID, clientSecret, redirectURI string) *oauth2.Config {
	return NewOAuthConfig(clientID, clientSecret, redirectURI, a.cfg.AuthorizeURL, a.cfg.TokenURL, a.cfg.Scopes)
}

func (a *OAuthService) logDebug(format string, args ...any) {
	if a.cfg.Logger != nil {
		a.cfg.Logger.Printf(slog.LevelDebug, "Auth", format, args...)
	}
}

// Status returns the current in-memory authorization status without making network calls.
func (a *OAuthService) Status() storage.AuthorizationStatus {
	a.mu.Lock()
	defer a.mu.Unlock()

	var accountID *string
	if a.accountID != "" {
		accountID = new(a.accountID)
	}
	return storage.AuthorizationStatus{
		Configured:         a.hasClientCredentials(a.clientID, a.clientSecret),
		Connected:          a.tokens != nil,
		AccountID:          accountID,
		AccountDisplayName: storage.ClonePtr(a.accountDisplayName),
		AccountEmail:       storage.ClonePtr(a.accountEmail),
	}
}

// BuildAuthorizationURL constructs the provider authorization URL with PKCE S256 parameters.
func (a *OAuthService) BuildAuthorizationURL(redirectURI, state, codeVerifier string) (string, error) {
	a.mu.Lock()
	clientID := a.clientID
	clientSecret := a.clientSecret
	a.mu.Unlock()

	if !a.hasClientCredentials(clientID, clientSecret) {
		return "", a.missingCredsError()
	}

	effectiveRedirect := a.effectiveRedirectURI(redirectURI)
	authOpts := make([]oauth2.AuthCodeOption, 0, 1+len(a.cfg.AuthURLParams))
	if !a.cfg.DisablePKCE {
		authOpts = append(authOpts, oauth2.S256ChallengeOption(codeVerifier))
	}
	authOpts = append(authOpts, a.cfg.AuthURLParams...)
	return a.oauthConfig(clientID, clientSecret, effectiveRedirect).AuthCodeURL(state, authOpts...), nil
}

// ExchangeAndLoadProfile exchanges the authorization code for tokens, validates required
// scopes, and fetches the verified account profile without mutating in-memory state.
func (a *OAuthService) ExchangeAndLoadProfile(
	ctx context.Context,
	code string,
	codeVerifier string,
	redirectURI string,
) (TokenSet, AccountProfile, error) {
	a.mu.Lock()
	clientID := a.clientID
	clientSecret := a.clientSecret
	a.mu.Unlock()

	if !a.hasClientCredentials(clientID, clientSecret) {
		return TokenSet{}, AccountProfile{}, a.missingCredsError()
	}

	effectiveRedirect := a.effectiveRedirectURI(redirectURI)
	var tokenSet TokenSet
	var err error
	if a.cfg.ExchangeToken != nil {
		tokenSet, err = a.cfg.ExchangeToken(
			ctx,
			a.httpClient,
			clientID,
			clientSecret,
			code,
			codeVerifier,
			effectiveRedirect,
			a.clock.Now(),
		)
	} else {
		tokenSet, err = ExchangeCode(
			ctx,
			a.httpClient,
			a.oauthConfig(clientID, clientSecret, effectiveRedirect),
			code,
			codeVerifier,
			a.cfg.TokenEndpoint,
			a.clock.Now(),
			a.cfg.ExchangeParams...,
		)
	}
	if err != nil {
		return TokenSet{}, AccountProfile{}, err
	}
	if a.cfg.RequiredScope != "" {
		if !tokenSet.ScopePresent || !hasScope(tokenSet.Scope, a.cfg.RequiredScope) {
			return TokenSet{}, AccountProfile{}, a.missingScopeError()
		}
		tokenSet.Scope = a.cfg.RequiredScope
	} else {
		tokenSet.Scope = ""
	}
	if a.cfg.LoadProfile == nil {
		return TokenSet{}, AccountProfile{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Account profile loader is unavailable",
			Details: map[string]any{"provider_type": a.cfg.ProviderType},
		}
	}

	profile, err := a.cfg.LoadProfile(ctx, a.httpClient, tokenSet.AccessToken)
	if err != nil {
		return TokenSet{}, AccountProfile{}, err
	}
	return tokenSet, profile, nil
}

// RefreshTokens executes a single non-retrying OAuth refresh-token exchange and validates
// required scopes without mutating in-memory state.
func (a *OAuthService) RefreshTokens(ctx context.Context, refreshToken, prevScope string) (TokenSet, error) {
	a.mu.Lock()
	clientID := a.clientID
	clientSecret := a.clientSecret
	a.mu.Unlock()

	if !a.hasClientCredentials(clientID, clientSecret) {
		return TokenSet{}, a.missingCredsError()
	}

	a.logDebug("Refreshing provider authorization provider=%s", a.cfg.ProviderType)
	var tokenSet TokenSet
	var err error
	if a.cfg.RefreshToken != nil {
		tokenSet, err = a.cfg.RefreshToken(
			ctx,
			a.httpClient,
			clientID,
			clientSecret,
			refreshToken,
			a.clock.Now(),
		)
	} else {
		tokenSet, err = RefreshToken(
			ctx,
			a.httpClient,
			a.oauthConfig(clientID, clientSecret, a.cfg.RedirectURI),
			refreshToken,
			a.cfg.TokenEndpoint,
			a.clock.Now(),
		)
	}
	if err != nil {
		return TokenSet{}, err
	}
	if a.cfg.RequiredScope != "" {
		effectiveScope := prevScope
		if tokenSet.ScopePresent {
			effectiveScope = tokenSet.Scope
		}
		if !hasScope(effectiveScope, a.cfg.RequiredScope) {
			return TokenSet{}, a.missingScopeError()
		}
		tokenSet.Scope = a.cfg.RequiredScope
		tokenSet.ScopePresent = true
	} else {
		tokenSet.Scope = ""
	}

	a.logDebug("Provider authorization refreshed provider=%s", a.cfg.ProviderType)
	return tokenSet, nil
}

// TokenSnapshot returns a point-in-time snapshot of the cached token state.
func (a *OAuthService) TokenSnapshot() (storage.TokenSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.tokens == nil {
		return storage.TokenSnapshot{}, a.notConnectedError()
	}
	return storage.TokenSnapshot{
		Version:      a.tokenSeq,
		AccessToken:  a.tokens.AccessToken,
		RefreshToken: a.tokens.RefreshToken,
		Scope:        a.tokens.Scope,
		Usable:       a.tokens.AccessToken != "" && !a.tokens.ExpiresSoon(a.clock.Now(), DefaultRefreshSkew),
	}, nil
}

// ApplyCredentials publishes newly persisted tokens and account identity into memory.
func (a *OAuthService) ApplyCredentials(tokens TokenSet, profile AccountProfile) {
	a.mu.Lock()
	a.tokens = new(tokens)
	a.tokenSeq++
	a.accountID = profile.ID
	a.accountDisplayName = storage.ClonePtr(profile.DisplayName)
	a.accountEmail = storage.ClonePtr(profile.Email)
	a.mu.Unlock()
}

// ApplyTokens updates the cached in-memory token set after a refresh commit.
func (a *OAuthService) ApplyTokens(tokens TokenSet) {
	a.mu.Lock()
	a.tokens = new(tokens)
	a.tokenSeq++
	a.mu.Unlock()
}

// ClearCredentials removes cached account tokens and profile while keeping client credentials.
func (a *OAuthService) ClearCredentials() {
	a.mu.Lock()
	a.tokens = nil
	a.tokenSeq++
	a.accountID = ""
	a.accountDisplayName = nil
	a.accountEmail = nil
	a.mu.Unlock()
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
	tokens := strings.FieldsFunc(scope, func(r rune) bool {
		return unicode.IsSpace(r) || r == ','
	})
	return slices.Contains(tokens, required)
}

type persistedAuthState struct {
	clientID           string
	clientSecret       string
	refreshToken       string
	scope              string
	accountID          string
	accountDisplayName *string
	accountEmail       *string
}

func parsePersistedAuthState(payload map[string]string, requireClientSecret bool) persistedAuthState {
	st := persistedAuthState{
		clientID:     payload["client_id"],
		refreshToken: payload["refresh_token"],
		scope:        payload["scope"],
		accountID:    payload["account_id"],
	}
	if requireClientSecret {
		st.clientSecret = payload["client_secret"]
	}
	if v, ok := payload["account_display_name"]; ok {
		st.accountDisplayName = new(v)
	}
	if v, ok := payload["account_email"]; ok {
		st.accountEmail = new(v)
	}
	return st
}

// compile-time interface assertion.
var _ storage.AuthService = (*OAuthService)(nil)
