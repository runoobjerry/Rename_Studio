package googledrive

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/oauth2"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const (
	AuthorizeURL = "https://accounts.google.com/o/oauth2/v2/auth"
	TokenURL     = "https://oauth2.googleapis.com/token"
	AboutURL     = "https://www.googleapis.com/drive/v3/about"
	Scope        = "https://www.googleapis.com/auth/drive.metadata"

	aboutUserFields = "user(permissionId,displayName,emailAddress)"
)

var scopeList = []string{Scope}

// AuthOptions configures optional endpoints and collaborators for Google Drive AuthService.
type AuthOptions struct {
	AuthorizeURL string
	TokenURL     string
	AboutURL     string
	HTTPClient   *http.Client
	Timeout      time.Duration
	Clock        cloud.Clock
	Logger       *logging.Logger
}

type aboutResponse struct {
	User *googleUser `json:"user"`
}

type googleUser struct {
	PermissionID string  `json:"permissionId"`
	DisplayName  *string `json:"displayName"`
	EmailAddress *string `json:"emailAddress"`
}

// AuthService implements Google OAuth 2.0 PKCE protocol exchange with a client secret,
// Drive /about account verification, required metadata scope validation, and in-memory
// token caching.
type AuthService struct {
	*cloud.OAuthService
}

// NewAuthService constructs a Google Drive AuthService from persisted state.
func NewAuthService(
	redirectURI string,
	initialState map[string]string,
	opts AuthOptions,
) *AuthService {
	authorizeURL := cmp.Or(opts.AuthorizeURL, AuthorizeURL)
	tokenURL := cmp.Or(opts.TokenURL, TokenURL)
	aboutURL := cmp.Or(opts.AboutURL, AboutURL)
	return &AuthService{
		OAuthService: cloud.NewOAuthService(cloud.OAuthServiceConfig{
			ProviderType: ProviderType,
			RedirectURI:  redirectURI,
			AuthorizeURL: authorizeURL,
			TokenURL:     tokenURL,
			Scopes:       scopeList,
			AuthURLParams: []oauth2.AuthCodeOption{
				oauth2.AccessTypeOffline,
				// Request a fresh offline grant for the selected account.
				oauth2.SetAuthURLParam("prompt", "consent select_account"),
			},
			TokenEndpoint: cloud.OAuthTokenEndpoint{
				ProviderType:   ProviderType,
				Service:        "google_drive authorization service",
				UnavailableMsg: "Google authorization service is unavailable",
			},
			LoadProfile: func(ctx context.Context, httpClient *http.Client, accessToken string) (cloud.AccountProfile, error) {
				return loadAccountProfile(ctx, httpClient, aboutURL, accessToken)
			},
			HTTPClient:          opts.HTTPClient,
			Timeout:             opts.Timeout,
			Clock:               opts.Clock,
			Logger:              opts.Logger,
			RequireClientSecret: true,
			RequiredScope:       Scope,
			MissingCredsMsg:     "Configure both Google OAuth Client ID and Client Secret first",
			NotConnectedMsg:     "Google Drive account is not connected",
			MissingScopeMsg:     "Google Drive metadata permission was not granted; connect again",
		}, initialState),
	}
}

func loadAccountProfile(ctx context.Context, httpClient *http.Client, aboutURL, accessToken string) (cloud.AccountProfile, error) {
	endpoint, err := buildAboutEndpoint(aboutURL)
	if err != nil {
		return cloud.AccountProfile{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Google Drive account service is unavailable",
			Details: map[string]any{"provider_type": ProviderType},
			Cause:   err,
		}
	}
	var resp aboutResponse
	err = cloud.GetBearerJSON(
		ctx,
		httpClient,
		endpoint,
		accessToken,
		ProviderType,
		"google_drive account service",
		"Google Drive account service is unavailable",
		"Google Drive returned invalid account data",
		&resp,
	)
	if err != nil {
		return cloud.AccountProfile{}, err
	}
	if resp.User == nil || resp.User.PermissionID == "" {
		return cloud.AccountProfile{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Google Drive returned invalid account data",
		}
	}
	return cloud.AccountProfile{
		ID:          resp.User.PermissionID,
		DisplayName: storage.ClonePtr(resp.User.DisplayName),
		Email:       storage.ClonePtr(resp.User.EmailAddress),
	}, nil
}

func buildAboutEndpoint(base string) (string, error) {
	parsed, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	q := parsed.Query()
	if q.Get("fields") == "" {
		q.Set("fields", aboutUserFields)
		parsed.RawQuery = q.Encode()
	}
	return parsed.String(), nil
}

// compile-time interface assertion.
var _ storage.AuthService = (*AuthService)(nil)
