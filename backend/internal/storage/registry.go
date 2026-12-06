package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

type ConfigField struct {
	Key       string `json:"key"`
	InputType string `json:"input_type"`
	Target    string `json:"target"`
	Required  bool   `json:"required"`
	Nullable  bool   `json:"nullable"`
}

type ProviderInfo struct {
	ProviderType      string          `json:"provider_type"`
	ConfigSchema      json.RawMessage `json:"config_schema"`
	ConfigFields      []ConfigField   `json:"config_fields"`
	Icon              string          `json:"icon"`
	Locations         []string        `json:"locations"`
	CanRename         bool            `json:"can_rename"`
	BrowserAuth       bool            `json:"browser_auth"`
	BrowserNavigation *string         `json:"browser_navigation"`
	LocalPicker       bool            `json:"local_picker"`
}

// TokenSource provides valid access tokens for cloud storage API requests.
type TokenSource interface {
	AccessToken(ctx context.Context, forceRefresh bool) (string, error)
}

// AuthService is a lightweight protocol and in-memory token cache component
// orchestrated by Manager. Implementations must not call back into Manager.
type AuthService interface {
	Status() AuthorizationStatus
	BuildAuthorizationURL(redirectURI, state, codeVerifier string) (string, error)
	ExchangeAndLoadProfile(ctx context.Context, code, codeVerifier, redirectURI string) (TokenSet, AccountProfile, error)
	RefreshTokens(ctx context.Context, refreshToken, prevScope string) (TokenSet, error)
	TokenSnapshot() (TokenSnapshot, error)
	ApplyCredentials(tokens TokenSet, profile AccountProfile)
	ApplyTokens(tokens TokenSet)
	ClearCredentials()
}

type ConfigValidator func(config map[string]any) (map[string]any, error)
type DriverFactory func(record Record, tokens TokenSource) (Driver, error)
type AuthFactory func(record Record) (AuthService, error)

// ProviderDefinition combines public provider metadata with runtime hooks.
type ProviderDefinition struct {
	Info                ProviderInfo
	CacheDirectories    bool
	AcceptsClientSecret bool
	ValidateConfig      ConfigValidator
	DriverFactory       DriverFactory
	AuthFactory         AuthFactory
	RenameScope         func(record Record, fileID string, sources []FileItem) RenameScope
}

// Registry stores registered storage providers in registration order.
type Registry struct {
	mu          sync.RWMutex
	order       []string
	definitions map[string]ProviderDefinition
}

func NewRegistry(definitions []ProviderDefinition) (*Registry, error) {
	r := &Registry{
		order:       make([]string, 0, len(definitions)),
		definitions: make(map[string]ProviderDefinition, len(definitions)),
	}
	for _, d := range definitions {
		if err := r.Register(d); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *Registry) Register(def ProviderDefinition) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if def.Info.ProviderType == "" {
		return errors.New("missing provider type")
	}
	if _, exists := r.definitions[def.Info.ProviderType]; exists {
		return fmt.Errorf("duplicate provider type %q", def.Info.ProviderType)
	}
	if def.Info.BrowserAuth && def.AuthFactory == nil {
		return fmt.Errorf("provider %q enables browser_auth without AuthFactory", def.Info.ProviderType)
	}
	if !def.Info.BrowserAuth && def.AuthFactory != nil {
		return fmt.Errorf("provider %q sets AuthFactory without browser_auth", def.Info.ProviderType)
	}
	if def.AcceptsClientSecret && !def.Info.BrowserAuth {
		return fmt.Errorf("provider %q accepts client_secret without browser_auth", def.Info.ProviderType)
	}
	if def.Info.ConfigFields == nil {
		def.Info.ConfigFields = []ConfigField{}
	} else {
		def.Info.ConfigFields = slices.Clone(def.Info.ConfigFields)
	}
	if def.Info.Locations == nil {
		def.Info.Locations = []string{}
	} else {
		def.Info.Locations = slices.Clone(def.Info.Locations)
	}
	if def.Info.ConfigSchema != nil {
		def.Info.ConfigSchema = slices.Clone(def.Info.ConfigSchema)
	}
	def.Info.BrowserNavigation = ClonePtr(def.Info.BrowserNavigation)
	r.order = append(r.order, def.Info.ProviderType)
	r.definitions[def.Info.ProviderType] = def
	return nil
}

func (r *Registry) Definitions() []ProviderInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ProviderInfo, 0, len(r.order))
	for _, kind := range r.order {
		out = append(out, r.definitions[kind].Info)
	}
	return out
}

func (r *Registry) Definition(providerType string) (ProviderDefinition, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	def, ok := r.definitions[providerType]
	if !ok {
		return ProviderDefinition{}, &fault.Error{
			Code:    fault.Validation,
			Message: "Unknown storage provider",
			Details: map[string]any{"provider": providerType},
		}
	}
	return def, nil
}

func (r *Registry) ValidateConfig(providerType string, config map[string]any) (map[string]any, error) {
	def, err := r.Definition(providerType)
	if err != nil {
		return nil, err
	}
	if config == nil {
		return nil, &fault.Error{
			Code:    fault.Validation,
			Message: "Invalid storage configuration",
			Details: map[string]any{"provider": providerType},
		}
	}
	if def.ValidateConfig == nil {
		return CloneConfig(config), nil
	}
	validated, err := def.ValidateConfig(CloneConfig(config))
	if err != nil {
		return nil, &fault.Error{
			Code:    fault.Validation,
			Message: "Invalid storage configuration",
			Details: map[string]any{"provider": providerType},
			Cause:   err,
		}
	}
	return CloneConfig(validated), nil
}
