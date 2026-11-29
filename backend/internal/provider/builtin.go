package provider

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/local"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

//go:embed builtin.json
var builtin []byte

const (
	maxLocalRootPathRunes = 4096
	maxClientIDRunes      = 200
)

func Registry() (*storage.Registry, error) {
	var infos []storage.ProviderInfo
	if err := json.Unmarshal(builtin, &infos); err != nil {
		return nil, err
	}
	defs := make([]storage.ProviderDefinition, 0, len(infos))
	for _, info := range infos {
		def := storage.ProviderDefinition{Info: info}
		switch info.ProviderType {
		case "local":
			def.ValidateConfig = validateLocalConfig
			def.DriverFactory = func(record storage.Record, _ storage.AuthService) (storage.Driver, error) {
				root, ok := record.Config["root_path"].(string)
				if !ok || root == "" {
					return nil, &fault.Error{
						Code:    fault.Validation,
						Message: "Invalid storage configuration",
						Details: map[string]any{"provider": "local"},
					}
				}
				return local.NewDriver(root)
			}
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

func validateLocalConfig(config map[string]any) (map[string]any, error) {
	for k := range config {
		if k != "root_path" {
			return nil, fmt.Errorf("unexpected local config field %q", k)
		}
	}
	raw, ok := config["root_path"]
	if !ok {
		return nil, errors.New("missing root_path")
	}
	pathStr, ok := raw.(string)
	if !ok {
		return nil, errors.New("root_path must be a string")
	}
	n := utf8.RuneCountInString(pathStr)
	if n < 1 || n > maxLocalRootPathRunes {
		return nil, errors.New("invalid root_path length")
	}
	expanded, err := expandHome(pathStr)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return nil, errors.New("local root must be an existing directory")
	}
	return map[string]any{"root_path": resolved}, nil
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

func expandHome(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") || (os.PathSeparator == '\\' && strings.HasPrefix(path, `~\`)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, path[1:]), nil
	}
	return path, nil
}
