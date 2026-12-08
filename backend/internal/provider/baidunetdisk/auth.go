package baidunetdisk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

const (
	AuthorizeURL   = "https://pan.baidu.com/union/oauth/authorize"
	TokenURL       = "https://pan.baidu.com/xpan/oauth/get?method=token"
	RefreshURL     = "https://pan.baidu.com/xpan/oauth/get?method=refresh_token"
	UserInfoURL    = "https://pan.baidu.com/rest/2.0/xpan/nas"
	ScopeParam     = "basic,netdisk"
	RequiredScope  = "netdisk"
	authTypeDir    = "directory"
	defaultTTLSecs = 30 * 24 * 3600
)

// AuthOptions configures optional endpoints and collaborators for Baidu Netdisk AuthService.
type AuthOptions struct {
	AuthorizeURL string
	TokenURL     string
	RefreshURL   string
	UserInfoURL  string
	HTTPClient   *http.Client
	Timeout      time.Duration
	Clock        cloud.Clock
	Logger       *logging.Logger
}

type baiduTokenEnvelope struct {
	Errno int             `json:"errno"`
	Error string          `json:"error"`
	Data  json.RawMessage `json:"data"`
	baiduTokenPayload
}

type baiduTokenPayload struct {
	AccessToken  string          `json:"access_token"`
	RefreshToken string          `json:"refresh_token"`
	ExpiresIn    json.RawMessage `json:"expires_in"`
	Scope        *string         `json:"scope"`
}

// AuthService implements Baidu Netdisk directory OAuth 2.0 authorization, token exchange
// via pan.baidu.com/xpan/oauth/get?method=token, refresh-token renewal, uinfo profile
// verification, and in-memory token caching.
type AuthService struct {
	*cloud.OAuthService
}

// NewAuthService constructs a Baidu Netdisk AuthService from persisted state.
func NewAuthService(
	redirectURI string,
	initialState map[string]string,
	opts AuthOptions,
) *AuthService {
	authorizeURL := cmp.Or(opts.AuthorizeURL, AuthorizeURL)
	tokenURL := cmp.Or(opts.TokenURL, TokenURL)
	refreshURL := cmp.Or(opts.RefreshURL, RefreshURL)
	userInfoURL := cmp.Or(opts.UserInfoURL, UserInfoURL)

	return &AuthService{
		OAuthService: cloud.NewOAuthService(cloud.OAuthServiceConfig{
			ProviderType: ProviderType,
			RedirectURI:  redirectURI,
			AuthorizeURL: authorizeURL,
			AuthURLParams: []oauth2.AuthCodeOption{
				oauth2.SetAuthURLParam("scope", ScopeParam),
				oauth2.SetAuthURLParam("authorization_type", authTypeDir),
			},
			ExchangeToken: func(
				ctx context.Context,
				httpClient *http.Client,
				clientID, clientSecret, code, _, effectiveRedirect string,
				now time.Time,
			) (cloud.TokenSet, error) {
				return fetchTokenSet(ctx, httpClient, tokenURL, map[string]string{
					"grant_type":    "authorization_code",
					"code":          code,
					"client_id":     clientID,
					"client_secret": clientSecret,
					"redirect_uri":  effectiveRedirect,
				}, "", now)
			},
			RefreshToken: func(
				ctx context.Context,
				httpClient *http.Client,
				clientID, clientSecret, refreshToken string,
				now time.Time,
			) (cloud.TokenSet, error) {
				return fetchTokenSet(ctx, httpClient, refreshURL, map[string]string{
					"grant_type":    "refresh_token",
					"refresh_token": refreshToken,
					"client_id":     clientID,
					"client_secret": clientSecret,
				}, refreshToken, now)
			},
			LoadProfile: func(ctx context.Context, httpClient *http.Client, accessToken string) (cloud.AccountProfile, error) {
				return loadAccountProfile(ctx, httpClient, userInfoURL, accessToken)
			},
			HTTPClient:          opts.HTTPClient,
			Timeout:             opts.Timeout,
			Clock:               opts.Clock,
			Logger:              opts.Logger,
			DisablePKCE:         true,
			RequireClientSecret: true,
			RequiredScope:       RequiredScope,
			MissingCredsMsg:     "Configure both Baidu Netdisk App Key and Secret Key first",
			NotConnectedMsg:     "Baidu Netdisk account is not connected",
			MissingScopeMsg:     "Baidu Netdisk permission was not granted; connect again",
		}, initialState),
	}
}

func fetchTokenSet(
	ctx context.Context,
	httpClient *http.Client,
	baseURL string,
	params map[string]string,
	fallbackRefresh string,
	now time.Time,
) (cloud.TokenSet, error) {
	const unavailableMsg = "Baidu Netdisk authorization service is unavailable"
	endpoint, err := buildQueryEndpoint(baseURL, params)
	if err != nil {
		return cloud.TokenSet{}, unavailableError(unavailableMsg, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return cloud.TokenSet{}, unavailableError(unavailableMsg, err)
	}
	req.Header.Set("User-Agent", UserAgent)

	resp, err := httpClient.Do(req)
	if err != nil {
		return cloud.TokenSet{}, unavailableError(unavailableMsg, err)
	}
	body, readErr := cloud.ReadBounded(resp.Body, cloud.MaxAuthResponseBytes)
	_ = resp.Body.Close()
	if readErr != nil {
		return cloud.TokenSet{}, unavailableError(unavailableMsg, readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return cloud.TokenSet{}, cloud.AuthResponseError(ProviderType, resp.StatusCode, "baidu_netdisk authorization service", true)
	}

	var env baiduTokenEnvelope
	if err := cloud.DecodeJSONObject(body, &env); err != nil {
		return cloud.TokenSet{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Baidu Netdisk returned invalid token data",
			Details: map[string]any{"provider_type": ProviderType},
		}
	}
	if env.Error != "" {
		return cloud.TokenSet{}, &fault.Error{
			Code:    fault.Authentication,
			Message: "Baidu Netdisk authorization was rejected; reconnect the account",
			Details: cloud.HTTPErrorDetails(ProviderType, resp.StatusCode, []string{env.Error}),
		}
	}
	if env.Errno != 0 {
		return cloud.TokenSet{}, mapTokenErrno(resp.StatusCode, env.Errno)
	}

	payload := env.baiduTokenPayload
	if len(env.Data) > 0 && string(env.Data) != "null" {
		if err := cloud.DecodeJSONObject(env.Data, &payload); err != nil {
			return cloud.TokenSet{}, &fault.Error{
				Code:    fault.Provider,
				Message: "Baidu Netdisk returned invalid token data",
				Details: map[string]any{"provider_type": ProviderType},
			}
		}
	}
	if payload.AccessToken == "" {
		return cloud.TokenSet{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Identity provider did not return an access token",
		}
	}
	refresh := cmp.Or(payload.RefreshToken, fallbackRefresh)
	if refresh == "" {
		return cloud.TokenSet{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Identity provider did not return a refresh token",
		}
	}
	var scope string
	var scopePresent bool
	if payload.Scope != nil {
		scope = *payload.Scope
		scopePresent = true
	}
	return cloud.TokenSet{
		AccessToken:  payload.AccessToken,
		RefreshToken: refresh,
		ExpiresAt:    now.Add(parseExpiresIn(payload.ExpiresIn)),
		Scope:        scope,
		ScopePresent: scopePresent,
	}, nil
}

func parseExpiresIn(raw json.RawMessage) time.Duration {
	trimmed := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if secs, err := strconv.ParseFloat(trimmed, 64); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(int64(secs)) * time.Second
	}
	return time.Duration(defaultTTLSecs) * time.Second
}

func mapTokenErrno(status, errno int) *fault.Error {
	if errno == 31034 || errno == 9013 {
		return MapBaiduErrno(status, errno)
	}
	return &fault.Error{
		Code:    fault.Authentication,
		Message: "Baidu Netdisk authorization was rejected; reconnect the account",
		Details: cloud.HTTPErrorDetails(ProviderType, status, []string{strconv.Itoa(errno)}),
	}
}

func loadAccountProfile(
	ctx context.Context,
	httpClient *http.Client,
	userInfoURL string,
	accessToken string,
) (cloud.AccountProfile, error) {
	const unavailableMsg = "Baidu Netdisk account service is unavailable"
	endpoint, err := buildQueryEndpoint(userInfoURL, map[string]string{
		"method":       "uinfo",
		"access_token": accessToken,
	})
	if err != nil {
		return cloud.AccountProfile{}, unavailableError(unavailableMsg, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return cloud.AccountProfile{}, unavailableError(unavailableMsg, err)
	}
	req.Header.Set("User-Agent", UserAgent)

	resp, err := httpClient.Do(req)
	if err != nil {
		return cloud.AccountProfile{}, unavailableError(unavailableMsg, err)
	}
	body, readErr := cloud.ReadBounded(resp.Body, cloud.MaxAuthResponseBytes)
	_ = resp.Body.Close()
	if readErr != nil {
		return cloud.AccountProfile{}, unavailableError(unavailableMsg, readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return cloud.AccountProfile{}, cloud.AuthResponseError(ProviderType, resp.StatusCode, "baidu_netdisk account service", false)
	}

	var info uinfoResponse
	if err := cloud.DecodeJSONObject(body, &info); err != nil {
		return cloud.AccountProfile{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Baidu Netdisk returned invalid account data",
			Details: map[string]any{"provider_type": ProviderType},
		}
	}
	if info.Errno != 0 {
		return cloud.AccountProfile{}, MapBaiduErrno(resp.StatusCode, info.Errno)
	}
	if info.UK <= 0 {
		return cloud.AccountProfile{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Baidu Netdisk returned invalid account data",
			Details: map[string]any{"provider_type": ProviderType},
		}
	}

	var displayName *string
	if name := cmp.Or(strings.TrimSpace(info.BaiduName), strings.TrimSpace(info.NetdiskName)); name != "" {
		displayName = &name
	}
	return cloud.AccountProfile{
		ID:          strconv.FormatInt(info.UK, 10),
		DisplayName: displayName,
	}, nil
}

func buildQueryEndpoint(base string, params map[string]string) (string, error) {
	parsed, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", errors.New("invalid Baidu Netdisk endpoint URL")
	}
	q := parsed.Query()
	for k, v := range params {
		q.Set(k, v)
	}
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

func sanitizeCause(err error) error {
	if uErr, ok := errors.AsType[*url.Error](err); ok {
		return &url.Error{Op: uErr.Op, URL: "<redacted>", Err: uErr.Err}
	}
	return err
}

func unavailableError(message string, cause error) error {
	return &fault.Error{
		Code:    fault.Provider,
		Message: message,
		Details: map[string]any{"provider_type": ProviderType},
		Cause:   sanitizeCause(cause),
	}
}

// compile-time interface assertion.
var _ storage.AuthService = (*AuthService)(nil)
