package onedrive

import (
	"net/http"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const ProviderType = "onedrive"

// DefaultWriteLimits defines the default write concurrency and rate limits for OneDrive.
var DefaultWriteLimits = scheduler.Limits{
	MaxConcurrency: 2,
	MinInterval:    200 * time.Millisecond,
}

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
		RenameScope:      renameScope,
		AuthFactory: func(record storage.Record, persist storage.AuthPersistFunc, guard storage.AuthGuardFunc) (storage.AuthService, error) {
			return NewAuthService(
				opts.RedirectURI,
				cloud.InitialAuthState(record),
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

func renameScope(_ storage.Record, _ string, sources []storage.FileItem) storage.RenameScope {
	if len(sources) == 0 {
		// A direct PATCH has no verified ancestry or remote-item identity.
		return storage.RenameScope{Exclusive: true}
	}
	scope := storage.RenameScope{Resources: make(map[storage.RenameResource]struct{}, len(sources)+1)}
	for _, source := range sources {
		if source.RenameResource.ID == "" || source.RenameParent.ID == "" {
			return storage.RenameScope{Exclusive: true}
		}
		scope.Resources[source.RenameResource] = struct{}{}
		scope.Resources[source.RenameParent] = struct{}{}
	}
	return scope
}

// ValidateConfig validates and normalizes OneDrive connection configuration.
func ValidateConfig(config map[string]any) (map[string]any, error) {
	return cloud.ValidateClientIDConfig(config, "OneDrive App ID")
}
