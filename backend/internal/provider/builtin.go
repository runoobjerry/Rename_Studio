package provider

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/local"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

//go:embed builtin.json
var builtin []byte

const maxClientIDRunes = 200

func Registry() (*storage.Registry, error) {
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
		case "onedrive":
			def.CacheDirectories = true
			def.ValidateConfig = validateCloudClientConfig("OneDrive App ID")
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
