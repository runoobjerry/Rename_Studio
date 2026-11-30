package googledrive

import (
	"net/http"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const ProviderType = "google_drive"

// DefaultWriteLimits defines the default write concurrency and rate limits for Google Drive.
var DefaultWriteLimits = scheduler.Limits{
	MaxConcurrency: 4,
	MinInterval:    100 * time.Millisecond,
}

// DefinitionOptions configures runtime hooks for the Google Drive ProviderDefinition.
type DefinitionOptions struct {
	RedirectURI  string
	AuthorizeURL string
	TokenURL     string
	AboutURL     string
	DriveRoot    string
	HTTPClient   *http.Client
	Clock        cloud.Clock
	Logger       *logging.Logger
}

// Definition binds Google Drive configuration validation, OAuth service factory, and Drive v3 driver factory.
func Definition(info storage.ProviderInfo, opts DefinitionOptions) storage.ProviderDefinition {
	return storage.ProviderDefinition{
		Info:                info,
		CacheDirectories:    true,
		AcceptsClientSecret: true,
		ValidateConfig:      ValidateConfig,
		RenameScope:         renameScope,
		AuthFactory: func(record storage.Record, persist storage.AuthPersistFunc, guard storage.AuthGuardFunc) (storage.AuthService, error) {
			return NewAuthService(
				opts.RedirectURI,
				cloud.InitialAuthState(record),
				persist,
				guard,
				AuthOptions{
					AuthorizeURL: opts.AuthorizeURL,
					TokenURL:     opts.TokenURL,
					AboutURL:     opts.AboutURL,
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
					Message: "Google Drive authentication service is unavailable",
					Cause:   ErrMissingAuth,
				}
			}
			return NewDriver(auth, DriverOptions{
				DriveRoot:  opts.DriveRoot,
				HTTPClient: opts.HTTPClient,
				Clock:      opts.Clock,
				Logger:     opts.Logger,
			}), nil
		},
	}
}

func renameScope(_ storage.Record, fileID string, sources []storage.FileItem) storage.RenameScope {
	if fileID != "" {
		return storage.RenameScope{Resources: map[storage.RenameResource]struct{}{{ID: fileID}: {}}}
	}
	scope := storage.RenameScope{Resources: make(map[storage.RenameResource]struct{}, len(sources)+1)}
	for _, file := range sources {
		scope.Resources[storage.RenameResource{ID: file.ID}] = struct{}{}
	}
	if len(sources) > 0 {
		if sources[0].RenameParent.ID == "" {
			return storage.RenameScope{Exclusive: true}
		}
		scope.Resources[sources[0].RenameParent] = struct{}{}
	}
	return scope
}

// ValidateConfig validates and normalizes Google Drive connection configuration.
func ValidateConfig(config map[string]any) (map[string]any, error) {
	return cloud.ValidateClientIDConfig(config, "Google OAuth Client ID")
}
