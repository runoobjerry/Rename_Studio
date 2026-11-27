package config

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type Settings struct {
	AppName            string
	LocalStorageRoot   string
	FrontendOrigin     string
	StorageStateFile   string
	StorageRedirectURI string
	DirectoryListings  CacheSettings
}

type CacheSettings struct {
	TTL, EmptyTTL float64 // seconds
	MaxEntries    int
}

func Load(backendDir string) (Settings, error) {
	root, err := filepath.Abs(backendDir)
	if err != nil {
		return Settings{}, err
	}
	env := make(map[string]string)
	for _, dir := range []string{filepath.Dir(root), root} {
		values, err := readEnv(filepath.Join(dir, ".env"))
		if err != nil {
			return Settings{}, err
		}
		for k, v := range values {
			env[k] = v
		}
	}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		env[strings.ToUpper(key)] = value
	}
	get := func(key, fallback string) string {
		if v, ok := env[key]; ok {
			return v
		}
		return fallback
	}

	local, set := env["LOCAL_STORAGE_ROOT"]
	if !set {
		local, err = documentsDirectory()
		if err != nil {
			return Settings{}, fmt.Errorf("locate Documents: %w", err)
		}
	}
	if local == "~" || strings.HasPrefix(local, "~/") || (os.PathSeparator == '\\' && strings.HasPrefix(local, `~\`)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return Settings{}, err
		}
		local = filepath.Join(home, local[1:])
	}
	if !filepath.IsAbs(local) {
		local = filepath.Join(root, local)
	}
	local, err = resolveExisting(local)
	if err != nil {
		return Settings{}, err
	}
	cache, err := readCache(filepath.Join(root, "cache.toml"))
	if err != nil {
		return Settings{}, fmt.Errorf("invalid cache.toml: %w", err)
	}
	return Settings{
		AppName:            get("APP_NAME", "Rename_Studio"),
		LocalStorageRoot:   local,
		FrontendOrigin:     get("FRONTEND_ORIGIN", "http://localhost:5173"),
		StorageStateFile:   get("STORAGE_STATE_FILE", filepath.Join(root, "settings.json")),
		StorageRedirectURI: get("STORAGE_REDIRECT_URI", "http://localhost:8000/auth/storage/callback"),
		DirectoryListings:  cache,
	}, nil
}

// Resolve existing parents even if Documents or the configured leaf is absent.
func resolveExisting(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		return resolved, err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", err
	}
	parent, err = resolveExisting(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}

func readCache(path string) (CacheSettings, error) {
	cache := CacheSettings{TTL: 600, EmptyTTL: 30, MaxEntries: 64}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cache, nil
	}
	if err != nil {
		return CacheSettings{}, err
	}
	var tables map[string]any
	if err := toml.Unmarshal(data, &tables); err != nil {
		return CacheSettings{}, errors.New("invalid TOML syntax")
	}
	for key, value := range tables {
		fields, ok := value.(map[string]any)
		if key != "directory_listings" || !ok {
			return CacheSettings{}, errors.New("expected [directory_listings]")
		}
		for key, value := range fields {
			switch key {
			case "ttl", "empty_ttl":
				seconds, ok := value.(float64)
				if n, integer := value.(int64); integer {
					seconds, ok = float64(n), true
				}
				if !ok || seconds <= 0 || math.IsInf(seconds, 0) || math.IsNaN(seconds) {
					return CacheSettings{}, fmt.Errorf("%s must be a positive finite number", key)
				}
				if key == "ttl" {
					cache.TTL = seconds
				} else {
					cache.EmptyTTL = seconds
				}
			case "max_entries":
				n, ok := value.(int64)
				if !ok || n <= 0 || n > math.MaxInt {
					return CacheSettings{}, errors.New("max_entries must be a positive integer")
				}
				cache.MaxEntries = int(n)
			default:
				return CacheSettings{}, errors.New("unknown directory_listings field")
			}
		}
	}
	return cache, nil
}
