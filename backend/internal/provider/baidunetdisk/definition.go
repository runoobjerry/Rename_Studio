package baidunetdisk

import (
	"net/http"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

const ProviderType = "baidu_netdisk"

// DefaultWriteLimits defines conservative default write concurrency and rate limits for Baidu Netdisk.
var DefaultWriteLimits = scheduler.Limits{
	MaxConcurrency: 2,
	MinInterval:    300 * time.Millisecond,
}

// DefinitionOptions configures runtime hooks for the Baidu Netdisk ProviderDefinition.
type DefinitionOptions struct {
	RedirectURI  string
	AuthorizeURL string
	TokenURL     string
	RefreshURL   string
	UserInfoURL  string
	APIRoot      string
	HTTPClient   *http.Client
	Clock        cloud.Clock
	Logger       *logging.Logger
}

// Definition binds Baidu Netdisk configuration validation, OAuth service factory,
// and XPan driver factory.
func Definition(info storage.ProviderInfo, opts DefinitionOptions) storage.ProviderDefinition {
	return storage.ProviderDefinition{
		Info:                info,
		CacheDirectories:    true,
		AcceptsClientSecret: true,
		ValidateConfig:      ValidateConfig,
		RenameScope:         renameScope,
		AuthFactory: func(record storage.Record) (storage.AuthService, error) {
			return NewAuthService(
				opts.RedirectURI,
				cloud.InitialAuthState(record),
				AuthOptions{
					AuthorizeURL: opts.AuthorizeURL,
					TokenURL:     opts.TokenURL,
					RefreshURL:   opts.RefreshURL,
					UserInfoURL:  opts.UserInfoURL,
					HTTPClient:   opts.HTTPClient,
					Clock:        opts.Clock,
					Logger:       opts.Logger,
				},
			), nil
		},
		DriverFactory: func(_ storage.Record, tokens storage.TokenSource) (storage.Driver, error) {
			if tokens == nil {
				return nil, &fault.Error{
					Code:    fault.Provider,
					Message: "Baidu Netdisk authentication service is unavailable",
					Cause:   ErrMissingAuth,
				}
			}
			return NewDriver(tokens, DriverOptions{
				APIRoot:    opts.APIRoot,
				HTTPClient: opts.HTTPClient,
				Clock:      opts.Clock,
				Logger:     opts.Logger,
			}), nil
		},
	}
}

func renameScope(_ storage.Record, fileID string, sources []storage.FileItem) storage.RenameScope {
	if fileID != "" || len(sources) == 0 {
		// Direct single-item rename resolves current path and type lazily.
		return storage.RenameScope{Exclusive: true}
	}
	scope := storage.RenameScope{Resources: make(map[storage.RenameResource]struct{}, len(sources)+1)}
	for _, src := range sources {
		if src.IsDirectory || src.RenameResource.ID == "" || src.RenameParent.ID == "" {
			// Directory renames cascade across descendant paths.
			return storage.RenameScope{Exclusive: true}
		}
		scope.Resources[src.RenameResource] = struct{}{}
		scope.Resources[src.RenameParent] = struct{}{}
	}
	return scope
}

// ValidateConfig validates and normalizes Baidu Netdisk connection configuration.
func ValidateConfig(config map[string]any) (map[string]any, error) {
	return cloud.ValidateClientIDConfig(config, "Baidu Netdisk App Key")
}
