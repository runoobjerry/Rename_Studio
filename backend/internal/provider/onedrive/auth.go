package onedrive

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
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
	*cloud.OAuthService
}

// NewAuthService constructs a OneDrive AuthService from persisted state.
func NewAuthService(
	redirectURI string,
	initialState map[string]string,
	persist storage.AuthPersistFunc,
	guard storage.AuthGuardFunc,
	opts AuthOptions,
) *AuthService {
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
	return &AuthService{
		OAuthService: cloud.NewOAuthService(cloud.OAuthServiceConfig{
			ProviderType: ProviderType,
			RedirectURI:  redirectURI,
			AuthorizeURL: authorizeURL,
			TokenURL:     tokenURL,
			Scopes:       scopeList,
			AuthURLParams: []oauth2.AuthCodeOption{
				oauth2.SetAuthURLParam("response_mode", "query"),
				// Always show the account chooser so the browser does not silently reuse the wrong Microsoft account.
				oauth2.SetAuthURLParam("prompt", "select_account"),
			},
			ExchangeParams: []oauth2.AuthCodeOption{
				oauth2.SetAuthURLParam("scope", Scopes),
			},
			TokenEndpoint: cloud.OAuthTokenEndpoint{
				ProviderType:   ProviderType,
				Service:        "onedrive authorization service",
				UnavailableMsg: "Microsoft identity service is unavailable",
			},
			LoadProfile: func(ctx context.Context, httpClient *http.Client, accessToken string) (cloud.AccountProfile, error) {
				return loadAccountProfile(ctx, httpClient, graphMeURL, accessToken)
			},
			Persist:           persist,
			Guard:             guard,
			HTTPClient:        opts.HTTPClient,
			Timeout:           opts.Timeout,
			Clock:             opts.Clock,
			Logger:            opts.Logger,
			MissingCredsMsg:   "Configure the OneDrive App ID first",
			InvalidStateMsg:   "OneDrive authorization state is invalid or expired",
			NotConnectedMsg:   "OneDrive account is not connected",
			StorageChangedMsg: "Storage changed during authorization",
			RefreshChangedMsg: "Storage changed during token refresh",
			FinishingMsg:      "OneDrive authorization is still being completed",
		}, initialState),
	}
}

func loadAccountProfile(ctx context.Context, httpClient *http.Client, graphMeURL, accessToken string) (cloud.AccountProfile, error) {
	var profile accountProfile
	err := cloud.GetBearerJSON(
		ctx,
		httpClient,
		graphMeURL,
		accessToken,
		ProviderType,
		"onedrive account service",
		"Microsoft Graph is unavailable",
		"Microsoft Graph returned invalid account data",
		&profile,
	)
	if err != nil {
		return cloud.AccountProfile{}, err
	}
	// Graph user ID is the stable account identity, distinct from app client_id or drive ID.
	if profile.ID == "" {
		return cloud.AccountProfile{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Microsoft Graph did not return an account ID",
		}
	}
	email := profile.Mail.optional()
	if email == nil {
		email = profile.UserPrincipalName.optional()
	}
	return cloud.AccountProfile{
		ID:          string(profile.ID),
		DisplayName: profile.DisplayName.optional(),
		Email:       email,
	}, nil
}

// compile-time interface assertion.
var _ storage.AuthService = (*AuthService)(nil)
