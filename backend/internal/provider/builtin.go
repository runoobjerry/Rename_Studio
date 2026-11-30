package provider

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/googledrive"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/local"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/onedrive"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

//go:embed builtin.json
var builtin []byte

const (
	// DefaultRedirectURI matches config.Load's default STORAGE_REDIRECT_URI.
	DefaultRedirectURI = "http://localhost:8000/auth/storage/callback"
)

type registryConfig struct {
	redirectURI string
	logger      *logging.Logger
}

// Option configures optional dependencies for built-in cloud providers.
type Option func(*registryConfig)

// WithRedirectURI sets the OAuth callback redirect URI for cloud providers.
func WithRedirectURI(uri string) Option {
	return func(cfg *registryConfig) {
		if uri != "" {
			cfg.redirectURI = uri
		}
	}
}

// WithLogger attaches a sanitized logger to cloud providers.
func WithLogger(logger *logging.Logger) Option {
	return func(cfg *registryConfig) {
		cfg.logger = logger
	}
}

func Registry(opts ...Option) (*storage.Registry, error) {
	cfg := registryConfig{redirectURI: DefaultRedirectURI}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	var infos []storage.ProviderInfo
	if err := json.Unmarshal(builtin, &infos); err != nil {
		return nil, err
	}
	defs := make([]storage.ProviderDefinition, 0, len(infos))
	for _, info := range infos {
		var def storage.ProviderDefinition
		switch info.ProviderType {
		case local.ProviderType:
			def = local.Definition(info)
		case onedrive.ProviderType:
			def = onedrive.Definition(info, onedrive.DefinitionOptions{
				RedirectURI: cfg.redirectURI,
				Logger:      cfg.logger,
			})
		case googledrive.ProviderType:
			def = googledrive.Definition(info, googledrive.DefinitionOptions{
				RedirectURI: cfg.redirectURI,
				Logger:      cfg.logger,
			})
		default:
			return nil, fmt.Errorf("unknown builtin provider %q", info.ProviderType)
		}
		defs = append(defs, def)
	}
	return storage.NewRegistry(defs)
}
