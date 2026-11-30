package cloud

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"golang.org/x/oauth2"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

const (
	// DefaultAuthTimeout matches the 20s timeout used for OAuth token and profile calls.
	DefaultAuthTimeout = 20 * time.Second
	// DefaultRefreshSkew triggers proactive access token refresh 60s before expiry.
	DefaultRefreshSkew = 60 * time.Second
	// MaxAuthResponseBytes bounds OAuth/profile responses to prevent unbounded memory use.
	MaxAuthResponseBytes = 1 << 20

	defaultTokenTTLSeconds int64 = 3600
)

// TokenSet stores in-memory OAuth access and refresh tokens. Access tokens are never persisted.
type TokenSet struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
	Scope        string
	ScopePresent bool
}

// ExpiresSoon reports whether the token is expired or within skew of expiring.
func (t TokenSet) ExpiresSoon(now time.Time, skew time.Duration) bool {
	return !t.ExpiresAt.After(now.Add(skew))
}

// OAuthTokenEndpoint holds sanitized provider diagnostics for token endpoint calls.
type OAuthTokenEndpoint struct {
	ProviderType   string
	Service        string
	UnavailableMsg string
}

// GenerateState returns a cryptographically random URL-safe OAuth state string.
func GenerateState() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// NewOAuthConfig constructs an oauth2.Config pinned to AuthStyleInParams so
// golang.org/x/oauth2 never performs a hidden second request for auth-style probing.
func NewOAuthConfig(clientID, clientSecret, redirectURI, authURL, tokenURL string, scopes []string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURI,
		Scopes:       scopes,
		Endpoint: oauth2.Endpoint{
			AuthURL:   authURL,
			TokenURL:  tokenURL,
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}
}

// ExchangeCode exchanges an authorization code with a PKCE verifier via golang.org/x/oauth2
// in a single non-retrying HTTP call using httpClient.
func ExchangeCode(
	ctx context.Context,
	httpClient *http.Client,
	cfg *oauth2.Config,
	code string,
	verifier string,
	ep OAuthTokenEndpoint,
	now time.Time,
	extraOpts ...oauth2.AuthCodeOption,
) (TokenSet, error) {
	opts := make([]oauth2.AuthCodeOption, 0, len(extraOpts)+1)
	opts = append(opts, oauth2.VerifierOption(verifier))
	opts = append(opts, extraOpts...)

	oauthCtx := context.WithValue(ctx, oauth2.HTTPClient, httpClient)
	tok, err := cfg.Exchange(oauthCtx, code, opts...)
	if err != nil {
		return TokenSet{}, classifyOAuthError(err, ep)
	}
	return tokenSetFromOAuth2(tok, "", now)
}

// RefreshToken refreshes an access token via golang.org/x/oauth2 in a single
// non-retrying HTTP call using httpClient.
func RefreshToken(
	ctx context.Context,
	httpClient *http.Client,
	cfg *oauth2.Config,
	refreshToken string,
	ep OAuthTokenEndpoint,
	now time.Time,
) (TokenSet, error) {
	oauthCtx := context.WithValue(ctx, oauth2.HTTPClient, httpClient)
	// Expired placeholder with empty access token forces exactly one refresh POST.
	seed := &oauth2.Token{
		RefreshToken: refreshToken,
		Expiry:       time.Unix(1, 0),
	}
	tok, err := cfg.TokenSource(oauthCtx, seed).Token()
	if err != nil {
		return TokenSet{}, classifyOAuthError(err, ep)
	}
	return tokenSetFromOAuth2(tok, refreshToken, now)
}

func classifyOAuthError(err error, ep OAuthTokenEndpoint) *fault.Error {
	var rErr *oauth2.RetrieveError
	if errors.As(err, &rErr) && rErr.Response != nil {
		// Never expose rErr.Body or rErr.Error(), which may contain upstream secrets.
		return AuthResponseError(ep.ProviderType, rErr.Response.StatusCode, ep.Service, true)
	}
	return &fault.Error{
		Code:    fault.Provider,
		Message: ep.UnavailableMsg,
		Details: map[string]any{"provider_type": ep.ProviderType},
		Cause:   err,
	}
}

func tokenSetFromOAuth2(tok *oauth2.Token, fallbackRefresh string, now time.Time) (TokenSet, error) {
	if tok == nil || tok.AccessToken == "" {
		return TokenSet{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Identity provider did not return an access token",
		}
	}
	refresh := tok.RefreshToken
	if refresh == "" {
		refresh = fallbackRefresh
	}
	if refresh == "" {
		return TokenSet{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Identity provider did not return a refresh token",
		}
	}
	var scope string
	var scopePresent bool
	if rawScope := tok.Extra("scope"); rawScope != nil {
		s, ok := rawScope.(string)
		if !ok {
			return TokenSet{}, &fault.Error{
				Code:    fault.Provider,
				Message: "Identity provider returned invalid token data",
			}
		}
		scope = s
		scopePresent = true
	}
	return TokenSet{
		AccessToken:  tok.AccessToken,
		RefreshToken: refresh,
		ExpiresAt:    now.Add(tokenTTL(tok)),
		Scope:        scope,
		ScopePresent: scopePresent,
	}, nil
}

func tokenTTL(tok *oauth2.Token) time.Duration {
	if raw := tok.Extra("expires_in"); raw != nil {
		if f, ok := raw.(float64); ok {
			if f <= 0 {
				return 0
			}
			return time.Duration(int64(f)) * time.Second
		}
	}
	if !tok.Expiry.IsZero() {
		if d := time.Until(tok.Expiry); d > 0 {
			return d
		}
		return 0
	}
	return time.Duration(defaultTokenTTLSeconds) * time.Second
}

// NewHTTPClient negotiates HTTP/2 or HTTP/1.1, sets explicit timeouts, and
// disables redirects to keep Authorization headers and OAuth credentials on the original request.
func NewHTTPClient(timeout time.Duration) *http.Client {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		Protocols:             &protocols,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// GetBearerJSON sends a single non-retrying authenticated GET request to an account profile endpoint.
func GetBearerJSON(
	ctx context.Context,
	httpClient *http.Client,
	endpoint string,
	accessToken string,
	providerType string,
	service string,
	unavailableMsg string,
	invalidDataMsg string,
	out any,
) error {
	unavailable := func(cause error) error {
		return &fault.Error{
			Code:    fault.Provider,
			Message: unavailableMsg,
			Details: map[string]any{"provider_type": providerType},
			Cause:   cause,
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return unavailable(err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := httpClient.Do(req)
	if err != nil {
		return unavailable(err)
	}
	body, readErr := readBounded(resp.Body, MaxAuthResponseBytes)
	_ = resp.Body.Close()
	if readErr != nil {
		return unavailable(readErr)
	}
	// Classify refusals before parsing JSON: throttling and outages may return non-JSON bodies.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return AuthResponseError(providerType, resp.StatusCode, service, false)
	}
	if !bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) || json.Unmarshal(body, out) != nil {
		return &fault.Error{
			Code:    fault.Provider,
			Message: invalidDataMsg,
			Details: map[string]any{"provider_type": providerType},
		}
	}
	return nil
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response body exceeded %d bytes", limit)
	}
	return data, nil
}
