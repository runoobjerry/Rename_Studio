package config

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename/scheduler"
)

type Settings struct {
	AppName            string
	LocalStorageRoot   string
	FrontendOrigin     string
	StorageStateFile   string
	StorageRedirectURI string
	DirectoryListings  CacheSettings
	RenameWrites       map[string]scheduler.Limits
}

type CacheSettings struct {
	TTL, EmptyTTL float64 // seconds
	MaxEntries    int
}

const (
	StandaloneOrigin      = "http://localhost:8000"
	StandaloneRedirectURI = "http://localhost:8000/auth/storage/callback"
)

func Load(backendDir string, writeDefaults map[string]scheduler.Limits) (Settings, error) {
	return load(backendDir, true, writeDefaults)
}

// LoadStandalone loads configuration rooted at dataDir without reading parent
// directories, and pins FrontendOrigin and StorageRedirectURI to the local release host.
func LoadStandalone(dataDir string, writeDefaults map[string]scheduler.Limits) (Settings, error) {
	settings, err := load(dataDir, false, writeDefaults)
	if err != nil {
		return Settings{}, err
	}
	settings.FrontendOrigin = StandaloneOrigin
	settings.StorageRedirectURI = StandaloneRedirectURI
	return settings, nil
}

func load(baseDir string, includeParentEnv bool, writeDefaults map[string]scheduler.Limits) (Settings, error) {
	root, err := filepath.Abs(baseDir)
	if err != nil {
		return Settings{}, err
	}
	envDirs := []string{root}
	if includeParentEnv {
		envDirs = []string{filepath.Dir(root), root}
	}
	env := make(map[string]string)
	for _, dir := range envDirs {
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
	writes, err := readRenameWrites(filepath.Join(root, "providers"), writeDefaults)
	if err != nil {
		return Settings{}, err
	}
	return Settings{
		AppName:            get("APP_NAME", "Rename_Studio"),
		LocalStorageRoot:   local,
		FrontendOrigin:     get("FRONTEND_ORIGIN", "http://localhost:5173"),
		StorageStateFile:   get("STORAGE_STATE_FILE", filepath.Join(root, "settings.json")),
		StorageRedirectURI: get("STORAGE_REDIRECT_URI", "http://localhost:8000/auth/storage/callback"),
		DirectoryListings:  cache,
		RenameWrites:       writes,
	}, nil
}

func readRenameWrites(dir string, writeDefaults map[string]scheduler.Limits) (map[string]scheduler.Limits, error) {
	policies := make(map[string]scheduler.Limits, len(writeDefaults))
	for provider, fallback := range writeDefaults {
		path := filepath.Join(dir, provider+".toml")
		policy, err := readRenameWritePolicy(path, fallback)
		if err != nil {
			return nil, fmt.Errorf("invalid %s: %w", path, err)
		}
		policies[provider] = policy
	}
	return policies, nil
}

func readRenameWritePolicy(path string, policy scheduler.Limits) (scheduler.Limits, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return policy, nil
	}
	if err != nil {
		return policy, err
	}
	var tables map[string]any
	if err := toml.Unmarshal(data, &tables); err != nil {
		return policy, errors.New("invalid TOML syntax")
	}
	for name, table := range tables {
		fields, ok := table.(map[string]any)
		if name != "rename" || !ok {
			return policy, fmt.Errorf("invalid table %q; expected [rename]", name)
		}
		for key, value := range fields {
			switch key {
			case "max_concurrency":
				n, ok := value.(int64)
				if !ok || n <= 0 || n > math.MaxInt {
					return policy, errors.New("rename.max_concurrency must be a positive integer")
				}
				policy.MaxConcurrency = int(n)
			case "min_interval":
				value, _ := value.(string)
				interval, err := time.ParseDuration(value)
				if err != nil || interval < 0 {
					return policy, errors.New("rename.min_interval must be a non-negative duration string")
				}
				policy.MinInterval = interval
			default:
				return policy, fmt.Errorf("unknown rename field %q", key)
			}
		}
	}
	return policy, nil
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
