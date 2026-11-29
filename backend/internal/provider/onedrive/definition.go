package onedrive

import (
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const (
	ProviderType     = "onedrive"
	maxClientIDRunes = 200
)

// DefinitionOptions configures runtime hooks for the OneDrive ProviderDefinition.
type DefinitionOptions struct {
	RedirectURI  string
	AuthorizeURL string
	TokenURL     string
	GraphMeURL   string
	GraphRoot    string
	HTTPClient   *http.Client
	Clock        cloud.Clock
	Logger       *logging.Logger
}

// Definition binds OneDrive configuration validation, OAuth service factory, and Graph driver factory.
func Definition(info storage.ProviderInfo, opts DefinitionOptions) storage.ProviderDefinition {
	return storage.ProviderDefinition{
		Info:             info,
		CacheDirectories: true,
		ValidateConfig:   ValidateConfig,
		AuthFactory: func(record storage.Record, persist storage.AuthPersistFunc, guard storage.AuthGuardFunc) (storage.AuthService, error) {
			return NewAuthService(
				opts.RedirectURI,
				initialStateFromRecord(record),
				persist,
				guard,
				AuthOptions{
					AuthorizeURL: opts.AuthorizeURL,
					TokenURL:     opts.TokenURL,
					GraphMeURL:   opts.GraphMeURL,
					HTTPClient:   opts.HTTPClient,
					Clock:        opts.Clock,
					Logger:       opts.Logger,
				},
			), nil
		},
		DriverFactory: func(_ storage.Record, auth storage.AuthService) (storage.Driver, error) {
			if auth == nil {
				return nil, &fault.Error{
					Code:    fault.Provider,
					Message: "OneDrive authentication service is unavailable",
					Cause:   ErrMissingAuth,
				}
			}
			return NewDriver(auth, DriverOptions{
				GraphRoot:  opts.GraphRoot,
				HTTPClient: opts.HTTPClient,
				Clock:      opts.Clock,
				Logger:     opts.Logger,
			}), nil
		},
	}
}

// ValidateConfig validates and normalizes OneDrive connection configuration.
func ValidateConfig(config map[string]any) (map[string]any, error) {
	for k := range config {
		if k != "client_id" {
			return nil, fmt.Errorf("unexpected config field %q", k)
		}
	}
	raw, exists := config["client_id"]
	if !exists || raw == nil {
		return map[string]any{"client_id": nil}, nil
	}
	clientID, ok := raw.(string)
	if !ok {
		return nil, fmt.Errorf("OneDrive App ID must be a string")
	}
	if utf8.RuneCountInString(clientID) > maxClientIDRunes {
		return nil, fmt.Errorf("OneDrive App ID exceeds maximum length")
	}
	trimmed := strings.TrimSpace(clientID)
	if trimmed == "" {
		return nil, fmt.Errorf("OneDrive App ID cannot be blank")
	}
	return map[string]any{"client_id": trimmed}, nil
}
