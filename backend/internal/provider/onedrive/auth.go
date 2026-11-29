package onedrive

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const (
	AuthorizeURL = "https://login.microsoftonline.com/consumers/oauth2/v2.0/authorize"
	TokenURL     = "https://login.microsoftonline.com/consumers/oauth2/v2.0/token"
	GraphMeURL   = "https://graph.microsoft.com/v1.0/me?$select=id,displayName,mail,userPrincipalName"
	Scopes       = "offline_access Files.ReadWrite User.Read"

	pendingAuthTTL = 10 * time.Minute
)

var scopeList = strings.Fields(Scopes)

// AuthOptions configures optional endpoints and collaborators for OneDriveAuthService.
type AuthOptions struct {
	AuthorizeURL string
	TokenURL     string
	GraphMeURL   string
	HTTPClient   *http.Client
	Timeout      time.Duration
	Clock        cloud.Clock
	Logger       *logging.Logger
}

type pendingAuth struct {
	codeVerifier string
	expiresAt    time.Time
	redirectURI  string
	generation   uint64
}

type accountProfile struct {
	ID                profileString `json:"id"`
	DisplayName       profileString `json:"displayName"`
	Mail              profileString `json:"mail"`
	UserPrincipalName profileString `json:"userPrincipalName"`
}

type profileString string

// Preserve Graph's optional-field semantics. The caller validates the required ID.
func (s *profileString) UnmarshalJSON(data []byte) error {
	var value string
	if json.Unmarshal(data, &value) != nil {
		value = ""
	}
	*s = profileString(value)
	return nil
}

func (s profileString) optional() *string {
	if s == "" {
		return nil
	}
	value := string(s)
	return &value
}

// AuthService manages Microsoft personal-account OAuth 2.0 PKCE authorization,
// account identity verification, and single-flight access token refresh.
type AuthService struct {
	redirectURI  string
	authorizeURL string
	tokenURL     string
	graphMeURL   string
	httpClient   *http.Client
	clock        cloud.Clock
	logger       *logging.Logger
	persist      storage.AuthPersistFunc
	guard        storage.AuthGuardFunc

	// refreshMu serializes concurrent token refreshes so batches share one refresh.
	refreshMu sync.Mutex
	// commitMu serializes generation changes with persistence and publication.
	// Acquire it before mu, and keep network requests outside both locks.
	commitMu sync.Mutex

	mu                 sync.Mutex
	generation         uint64
	finishing          uint64
	clientID           string
	tokens             *cloud.TokenSet
	accountID          string
	accountDisplayName *string
	accountEmail       *string
	pending            map[string]pendingAuth
}

// NewAuthService constructs a OneDrive AuthService from persisted state.
func NewAuthService(
	redirectURI string,
	initialState map[string]string,
	persist storage.AuthPersistFunc,
	guard storage.AuthGuardFunc,
	opts AuthOptions,
) *AuthService {
	clk := opts.Clock
	if clk == nil {
		clk = cloud.RealClock{}
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = cloud.DefaultAuthTimeout
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = cloud.NewHTTPClient(timeout)
	}
	authorizeURL := opts.AuthorizeURL
	if authorizeURL == "" {
		authorizeURL = AuthorizeURL
	}
	tokenURL := opts.TokenURL
	if tokenURL == "" {
		tokenURL = TokenURL
	}
	graphMeURL := opts.GraphMeURL
	if graphMeURL == "" {
		graphMeURL = GraphMeURL
	}
	svc := &AuthService{
		redirectURI:  redirectURI,
		authorizeURL: authorizeURL,
		tokenURL:     tokenURL,
		graphMeURL:   graphMeURL,
		httpClient:   httpClient,
		clock:        clk,
		logger:       opts.Logger,
		persist:      persist,
		guard:        guard,
		pending:      make(map[string]pendingAuth),
	}
	svc.loadInitialState(initialState)
	return svc
}

func (a *AuthService) loadInitialState(payload map[string]string) {
	clientID := payload["client_id"]
	if clientID != "" {
		a.clientID = clientID
	}
	refreshToken := payload["refresh_token"]
	if refreshToken != "" && a.clientID != "" {
		// Access tokens are never persisted; an expired placeholder triggers refresh on first use.
		a.tokens = &cloud.TokenSet{
			AccessToken:  "",
			RefreshToken: refreshToken,
			ExpiresAt:    a.clock.Now(),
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

func (a *AuthService) oauthConfig(clientID, redirectURI string) *oauth2.Config {
	return cloud.NewOAuthConfig(clientID, "", redirectURI, a.authorizeURL, a.tokenURL, scopeList)
}

func (a *AuthService) tokenEndpoint() cloud.OAuthTokenEndpoint {
	return cloud.OAuthTokenEndpoint{
		ProviderType:   ProviderType,
		Service:        "onedrive authorization service",
		UnavailableMsg: "Microsoft identity service is unavailable",
	}
}

func (a *AuthService) log(level slog.Level, format string, args ...any) {
	if a.logger != nil {
		a.logger.Printf(level, "Auth", format, args...)
	}
}

func (a *AuthService) checkGuard() error {
	if a.guard != nil {
		return a.guard()
	}
	return nil
}

// Status returns the currently committed authorization status without making network calls.
func (a *AuthService) Status() storage.AuthorizationStatus {
	a.mu.Lock()
	defer a.mu.Unlock()

	var accountID *string
	if a.accountID != "" {
		id := a.accountID
		accountID = &id
	}
	return storage.AuthorizationStatus{
		Configured:         a.clientID != "",
		Connected:          a.tokens != nil && a.finishing == 0,
		AccountID:          accountID,
		AccountDisplayName: storage.ClonePtr(a.accountDisplayName),
		AccountEmail:       storage.ClonePtr(a.accountEmail),
	}
}

// Disconnect removes saved account authorization while preserving the configured App ID.
func (a *AuthService) Disconnect() error {
	a.commitMu.Lock()
	defer a.commitMu.Unlock()
	if err := a.checkGuard(); err != nil {
		return err
	}

	a.mu.Lock()
	clientID := a.clientID
	a.mu.Unlock()

	if clientID != "" && a.persist != nil {
		cfg := map[string]any{"client_id": clientID}
		if err := a.persist(cfg, map[string]string{}, storage.AuthPersistOptions{RequireMutable: true}); err != nil {
			// Failed persistence preserves the last committed session in memory.
			return err
		}
	}

	a.mu.Lock()
	a.generation++
	a.finishing = 0
	clear(a.pending)
	a.tokens = nil
	a.accountID = ""
	a.accountDisplayName = nil
	a.accountEmail = nil
	a.mu.Unlock()
	return nil
}

// StartAuthorization creates a new single-slot PKCE OAuth authorization flow.
func (a *AuthService) StartAuthorization(redirectURI string) (storage.AuthorizationStart, error) {
	a.mu.Lock()
	clientID := a.clientID
	a.mu.Unlock()
	if clientID == "" {
		return storage.AuthorizationStart{}, &fault.Error{
			Code:    fault.Validation,
			Message: "Configure the OneDrive App ID first",
		}
	}
	state, err := cloud.GenerateState()
	if err != nil {
		return storage.AuthorizationStart{}, err
	}
	verifier := oauth2.GenerateVerifier()
	effectiveRedirect := redirectURI
	if effectiveRedirect == "" {
		effectiveRedirect = a.redirectURI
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
	clear(a.pending)
	a.pending[state] = pendingAuth{
		codeVerifier: verifier,
		expiresAt:    a.clock.Now().Add(pendingAuthTTL),
		redirectURI:  effectiveRedirect,
		generation:   a.generation,
	}
	a.mu.Unlock()

	authURL := a.oauthConfig(clientID, effectiveRedirect).AuthCodeURL(
		state,
		oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("response_mode", "query"),
		// Always show the account chooser so the browser does not silently reuse the wrong Microsoft account.
		oauth2.SetAuthURLParam("prompt", "select_account"),
	)
	return storage.AuthorizationStart{
		AuthorizationURL: authURL,
		State:            state,
	}, nil
}

// FinishAuthorization exchanges the authorization code, verifies the Graph account identity,
// and atomically persists the credentials before publishing them in memory.
func (a *AuthService) FinishAuthorization(ctx context.Context, code, state string) error {
	if err := a.checkGuard(); err != nil {
		return err
	}

	now := a.clock.Now()
	a.mu.Lock()
	for k, p := range a.pending {
		if !p.expiresAt.After(now) {
			delete(a.pending, k)
		}
	}
	pending, ok := a.pending[state]
	delete(a.pending, state)
	if !ok {
		a.mu.Unlock()
		return &fault.Error{
			Code:    fault.Authentication,
			Message: "OneDrive authorization state is invalid or expired",
		}
	}
	clientID := a.clientID
	a.finishing = pending.generation
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		if a.finishing == pending.generation {
			a.finishing = 0
		}
		a.mu.Unlock()
	}()

	tokenSet, err := cloud.ExchangeCode(
		ctx,
		a.httpClient,
		a.oauthConfig(clientID, pending.redirectURI),
		code,
		pending.codeVerifier,
		a.tokenEndpoint(),
		a.clock.Now(),
		oauth2.SetAuthURLParam("scope", Scopes),
	)
	if err != nil {
		return err
	}
	if err := a.checkGeneration(pending.generation, "Storage changed during authorization"); err != nil {
		return err
	}
	if err := a.checkGuard(); err != nil {
		return err
	}

	profile, err := a.loadAccountProfile(ctx, tokenSet.AccessToken)
	if err != nil {
		return err
	}
	a.commitMu.Lock()
	defer a.commitMu.Unlock()
	if err := a.checkGeneration(pending.generation, "Storage changed during authorization"); err != nil {
		return err
	}
	if err := a.checkGuard(); err != nil {
		return err
	}

	accountID := string(profile.ID)
	displayName := profile.DisplayName.optional()
	email := profile.Mail.optional()
	if email == nil {
		email = profile.UserPrincipalName.optional()
	}
	creds := buildCredentials(tokenSet.RefreshToken, accountID, displayName, email)
	if a.persist != nil {
		if err := a.persist(map[string]any{"client_id": clientID}, creds, storage.AuthPersistOptions{RequireMutable: true}); err != nil {
			return err
		}
	}

	a.mu.Lock()
	a.generation++ // A refresh of the previous credentials can no longer commit.
	a.tokens = &tokenSet
	a.accountID = accountID
	a.accountDisplayName = displayName
	a.accountEmail = email
	a.finishing = 0
	a.mu.Unlock()
	return nil
}

// AccessToken returns a valid access token, refreshing once across concurrent callers when needed.
func (a *AuthService) AccessToken(ctx context.Context, forceRefresh bool) (string, error) {
	a.mu.Lock()
	if a.finishing != 0 {
		a.mu.Unlock()
		return "", &fault.Error{
			Code:    fault.Authentication,
			Message: "OneDrive authorization is still being completed",
		}
	}
	if a.tokens == nil {
		a.mu.Unlock()
		return "", notConnectedError()
	}
	tokenBeforeRefresh := a.tokens.AccessToken
	expiresSoon := a.tokens.ExpiresSoon(a.clock.Now(), cloud.DefaultRefreshSkew)
	if !forceRefresh && !expiresSoon {
		token := a.tokens.AccessToken
		a.mu.Unlock()
		return token, nil
	}
	a.mu.Unlock()

	// Concurrent batches share a single refresh so rotating refresh tokens are not replayed.
	a.refreshMu.Lock()
	defer a.refreshMu.Unlock()

	a.mu.Lock()
	if a.finishing != 0 {
		a.mu.Unlock()
		return "", &fault.Error{
			Code:    fault.Authentication,
			Message: "OneDrive authorization is still being completed",
		}
	}
	if a.tokens == nil {
		a.mu.Unlock()
		return "", notConnectedError()
	}
	tokenWasRefreshed := a.tokens.AccessToken != tokenBeforeRefresh
	expiresSoon = a.tokens.ExpiresSoon(a.clock.Now(), cloud.DefaultRefreshSkew)
	if tokenWasRefreshed || (!forceRefresh && !expiresSoon) {
		token := a.tokens.AccessToken
		a.mu.Unlock()
		return token, nil
	}
	prevRefresh := a.tokens.RefreshToken
	clientID := a.clientID
	gen := a.generation
	accountID := a.accountID
	displayName := storage.ClonePtr(a.accountDisplayName)
	email := storage.ClonePtr(a.accountEmail)
	a.mu.Unlock()

	return a.refreshAccessToken(ctx, gen, clientID, prevRefresh, accountID, displayName, email)
}

func (a *AuthService) refreshAccessToken(
	ctx context.Context,
	gen uint64,
	clientID string,
	prevRefresh string,
	accountID string,
	displayName *string,
	email *string,
) (string, error) {
	a.log(slog.LevelDebug, "Refreshing provider authorization provider=onedrive")

	tokenSet, err := cloud.RefreshToken(
		ctx,
		a.httpClient,
		a.oauthConfig(clientID, a.redirectURI),
		prevRefresh,
		a.tokenEndpoint(),
		a.clock.Now(),
	)
	if err != nil {
		var fe *fault.Error
		if errors.As(err, &fe) && fe.Code == fault.Authentication {
			a.expireSession(gen, clientID)
		}
		return "", err
	}

	a.commitMu.Lock()
	defer a.commitMu.Unlock()
	if err := a.checkGeneration(gen, "Storage changed during token refresh"); err != nil {
		return "", err
	}

	creds := buildCredentials(tokenSet.RefreshToken, accountID, displayName, email)
	if a.persist != nil {
		// Token refresh rotation may happen during an active rename; do not require idle state.
		if err := a.persist(map[string]any{"client_id": clientID}, creds, storage.AuthPersistOptions{RequireMutable: false}); err != nil {
			return "", err
		}
	}

	a.mu.Lock()
	a.tokens = &tokenSet
	a.mu.Unlock()

	a.log(slog.LevelDebug, "Provider authorization refreshed provider=onedrive")
	return tokenSet.AccessToken, nil
}

func (a *AuthService) expireSession(gen uint64, clientID string) {
	// Provider-detected revocation can occur during execution; user edits remain blocked.
	a.commitMu.Lock()
	defer a.commitMu.Unlock()
	if a.checkGeneration(gen, "Storage changed during token refresh") != nil {
		return
	}

	if clientID != "" && a.persist != nil {
		if err := a.persist(map[string]any{"client_id": clientID}, map[string]string{}, storage.AuthPersistOptions{RequireMutable: false}); err != nil {
			return
		}
	}

	a.mu.Lock()
	a.generation++
	a.finishing = 0
	a.tokens = nil
	a.accountID = ""
	a.accountDisplayName = nil
	a.accountEmail = nil
	clear(a.pending)
	a.mu.Unlock()
}

func (a *AuthService) checkGeneration(expected uint64, message string) error {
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

func (a *AuthService) loadAccountProfile(ctx context.Context, accessToken string) (accountProfile, error) {
	var profile accountProfile
	err := cloud.GetBearerJSON(
		ctx,
		a.httpClient,
		a.graphMeURL,
		accessToken,
		ProviderType,
		"onedrive account service",
		"Microsoft Graph is unavailable",
		"Microsoft Graph returned invalid account data",
		&profile,
	)
	if err != nil {
		return accountProfile{}, err
	}
	// Graph user ID is the stable account identity, distinct from app client_id or drive ID.
	if profile.ID == "" {
		return accountProfile{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Microsoft Graph did not return an account ID",
		}
	}
	return profile, nil
}

func buildCredentials(refreshToken, accountID string, displayName, email *string) map[string]string {
	creds := make(map[string]string, 4)
	if refreshToken != "" {
		creds["refresh_token"] = refreshToken
	}
	if accountID != "" {
		creds["account_id"] = accountID
	}
	if displayName != nil && *displayName != "" {
		creds["account_display_name"] = *displayName
	}
	if email != nil && *email != "" {
		creds["account_email"] = *email
	}
	return creds
}

func initialStateFromRecord(record storage.Record) map[string]string {
	state := make(map[string]string, len(record.Credentials)+1)
	maps.Copy(state, record.Credentials)
	if cid, ok := record.Config["client_id"].(string); ok && cid != "" {
		state["client_id"] = cid
	}
	return state
}

func notConnectedError() error {
	return &fault.Error{
		Code:    fault.Authentication,
		Message: "OneDrive account is not connected",
		Details: map[string]any{"reason": "ACCOUNT_NOT_CONNECTED", "params": map[string]any{}},
	}
}
