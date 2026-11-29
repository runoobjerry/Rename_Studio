package provider

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/local"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/onedrive"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

//go:embed builtin.json
var builtin []byte

const (
	// DefaultRedirectURI matches config.Load's default STORAGE_REDIRECT_URI.
	DefaultRedirectURI = "http://localhost:8000/auth/storage/callback"
	maxClientIDRunes   = 200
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
		def := storage.ProviderDefinition{Info: info}
		switch info.ProviderType {
		case local.ProviderType:
			def = local.Definition(info)
		case onedrive.ProviderType:
			def = onedrive.Definition(info, onedrive.DefinitionOptions{
				RedirectURI: cfg.redirectURI,
				Logger:      cfg.logger,
			})
		case "google_drive":
			def.CacheDirectories = true
			def.AcceptsClientSecret = true
			def.ValidateConfig = validateCloudClientConfig("Google OAuth Client ID")
		default:
			return nil, fmt.Errorf("unknown builtin provider %q", info.ProviderType)
		}
		defs = append(defs, def)
	}
	return storage.NewRegistry(defs)
}

func validateCloudClientConfig(label string) storage.ConfigValidator {
	return func(config map[string]any) (map[string]any, error) {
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
			return nil, fmt.Errorf("%s must be a string", label)
		}
		if utf8.RuneCountInString(clientID) > maxClientIDRunes {
			return nil, fmt.Errorf("%s exceeds maximum length", label)
		}
		trimmed := strings.TrimSpace(clientID)
		if trimmed == "" {
			return nil, fmt.Errorf("%s cannot be blank", label)
		}
		return map[string]any{"client_id": trimmed}, nil
	}
}
