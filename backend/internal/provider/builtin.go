package provider

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/runoobjerry/Rename_Studio/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio/backend/internal/provider/baidunetdisk"
	"github.com/runoobjerry/Rename_Studio/backend/internal/provider/googledrive"
	"github.com/runoobjerry/Rename_Studio/backend/internal/provider/local"
	"github.com/runoobjerry/Rename_Studio/backend/internal/provider/onedrive"
	"github.com/runoobjerry/Rename_Studio/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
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

type builtinSpec struct {
	defaultWriteLimits scheduler.Limits
	build              func(info storage.ProviderInfo, cfg registryConfig) storage.ProviderDefinition
}

var builtinSpecs = map[string]builtinSpec{
	local.ProviderType: {
		defaultWriteLimits: local.DefaultWriteLimits,
		build: func(info storage.ProviderInfo, _ registryConfig) storage.ProviderDefinition {
			return local.Definition(info)
		},
	},
	onedrive.ProviderType: {
		defaultWriteLimits: onedrive.DefaultWriteLimits,
		build: func(info storage.ProviderInfo, cfg registryConfig) storage.ProviderDefinition {
			return onedrive.Definition(info, onedrive.DefinitionOptions{
				RedirectURI: cfg.redirectURI,
				Logger:      cfg.logger,
			})
		},
	},
	googledrive.ProviderType: {
		defaultWriteLimits: googledrive.DefaultWriteLimits,
		build: func(info storage.ProviderInfo, cfg registryConfig) storage.ProviderDefinition {
			return googledrive.Definition(info, googledrive.DefinitionOptions{
				RedirectURI: cfg.redirectURI,
				Logger:      cfg.logger,
			})
		},
	},
	baidunetdisk.ProviderType: {
		defaultWriteLimits: baidunetdisk.DefaultWriteLimits,
		build: func(info storage.ProviderInfo, cfg registryConfig) storage.ProviderDefinition {
			return baidunetdisk.Definition(info, baidunetdisk.DefinitionOptions{
				RedirectURI: cfg.redirectURI,
				Logger:      cfg.logger,
			})
		},
	},
}

// DefaultWriteLimits returns each built-in provider's default rename write policy.
func DefaultWriteLimits() map[string]scheduler.Limits {
	out := make(map[string]scheduler.Limits, len(builtinSpecs))
	for providerType, spec := range builtinSpecs {
		out[providerType] = spec.defaultWriteLimits
	}
	return out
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
		spec, ok := builtinSpecs[info.ProviderType]
		if !ok {
			return nil, fmt.Errorf("unknown builtin provider %q", info.ProviderType)
		}
		def := spec.build(info, cfg)
		if def.DriverFactory == nil {
			return nil, fmt.Errorf("builtin provider %q missing DriverFactory", info.ProviderType)
		}
		if hasClientSecretField(info.ConfigFields) != def.AcceptsClientSecret {
			return nil, fmt.Errorf("builtin provider %q client_secret metadata mismatch", info.ProviderType)
		}
		defs = append(defs, def)
	}
	return storage.NewRegistry(defs)
}

func hasClientSecretField(fields []storage.ConfigField) bool {
	for _, f := range fields {
		if f.Target == "client_secret" {
			return true
		}
	}
	return false
}
