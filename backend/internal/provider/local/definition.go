package local

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const maxLocalRootPathRunes = 4096

// DefaultWriteLimits defines the default write concurrency limits for the local provider.
var DefaultWriteLimits = scheduler.Limits{MaxConcurrency: 10}

// Config holds validated configuration for a local storage connection.
type Config struct {
	RootPath string
}

func (c Config) toMap() map[string]any {
	return map[string]any{"root_path": c.RootPath}
}

func parseConfig(raw map[string]any) (Config, error) {
	for k := range raw {
		if k != "root_path" {
			return Config{}, fmt.Errorf("unexpected local config field %q", k)
		}
	}
	val, ok := raw["root_path"]
	if !ok {
		return Config{}, errors.New("missing root_path")
	}
	pathStr, ok := val.(string)
	if !ok {
		return Config{}, errors.New("root_path must be a string")
	}
	n := utf8.RuneCountInString(pathStr)
	if n < 1 || n > maxLocalRootPathRunes {
		return Config{}, errors.New("invalid root_path length")
	}
	return Config{RootPath: pathStr}, nil
}

// Definition binds the local configuration validator and driver factory to its public metadata.
func Definition(info storage.ProviderInfo) storage.ProviderDefinition {
	return storage.ProviderDefinition{
		Info:           info,
		ValidateConfig: validateConfig,
		RenameScope:    renameScope,
		DriverFactory: func(record storage.Record, _ storage.AuthService) (storage.Driver, error) {
			cfg, err := parseConfig(record.Config)
			if err != nil {
				return nil, &fault.Error{
					Code:    fault.Validation,
					Message: "Invalid storage configuration",
					Details: map[string]any{"provider": ProviderType},
					Cause:   err,
				}
			}
			return NewDriver(cfg.RootPath)
		},
	}
}

// renameScope compares filesystem identities, including aliases and nested roots.
func renameScope(record storage.Record, _ string, _ []storage.FileItem) storage.RenameScope {
	cfg, err := parseConfig(record.Config)
	if err != nil {
		return storage.RenameScope{Exclusive: true}
	}
	path, err := filepath.EvalSymlinks(cfg.RootPath)
	if err != nil {
		return storage.RenameScope{Exclusive: true}
	}
	var chain []os.FileInfo
	for {
		dir, err := os.Open(path)
		if err != nil {
			return storage.RenameScope{Exclusive: true}
		}
		info, err := dir.Stat()
		_ = dir.Close()
		if err != nil || !info.IsDir() {
			return storage.RenameScope{Exclusive: true}
		}
		chain = append(chain, info)
		parent := filepath.Dir(path)
		if parent == path {
			return storage.RenameScope{LocalRoot: chain}
		}
		path = parent
	}
}

func validateConfig(config map[string]any) (map[string]any, error) {
	cfg, err := parseConfig(config)
	if err != nil {
		return nil, err
	}
	expanded, err := expandHome(cfg.RootPath)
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
	cfg.RootPath = resolved
	return cfg.toMap(), nil
}
