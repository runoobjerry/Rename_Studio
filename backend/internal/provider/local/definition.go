package local

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const maxLocalRootPathRunes = 4096

// Definition binds the local configuration validator and driver factory to its public metadata.
func Definition(info storage.ProviderInfo) storage.ProviderDefinition {
	return storage.ProviderDefinition{
		Info:           info,
		ValidateConfig: validateConfig,
		RenameScope:    renameScope,
		DriverFactory: func(record storage.Record, _ storage.AuthService) (storage.Driver, error) {
			root, ok := record.Config["root_path"].(string)
			if !ok || root == "" {
				return nil, &fault.Error{
					Code:    fault.Validation,
					Message: "Invalid storage configuration",
					Details: map[string]any{"provider": ProviderType},
				}
			}
			return NewDriver(root)
		},
	}
}

// renameScope compares filesystem identities, including aliases and nested roots.
func renameScope(record storage.Record, _ string, _ []storage.FileItem) storage.RenameScope {
	root, _ := record.Config["root_path"].(string)
	path, err := filepath.EvalSymlinks(root)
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
