package storage

import (
	"encoding/json"
	"fmt"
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

// Registry is assembled once, before serving requests. Definitions and the
// nested metadata are read-only after registration.
type Registry struct {
	definitions []ProviderInfo
}

func NewRegistry(definitions []ProviderInfo) (*Registry, error) {
	seen := make(map[string]bool)
	registered := make([]ProviderInfo, 0, len(definitions))
	for _, d := range definitions {
		if d.ProviderType == "" || seen[d.ProviderType] {
			return nil, fmt.Errorf("missing or duplicate provider type %q", d.ProviderType)
		}
		seen[d.ProviderType] = true
		if d.ConfigFields == nil {
			d.ConfigFields = []ConfigField{}
		}
		registered = append(registered, d)
	}
	return &Registry{definitions: registered}, nil
}

func (r *Registry) Definitions() []ProviderInfo { return r.definitions }
