package config

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/runoobjerry/Rename_Studio/backend/internal/rename/scheduler"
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
		maps.Copy(env, values)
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
	cache, writes, err := readConfig(filepath.Join(root, "config.toml"), writeDefaults)
	if err != nil {
		return Settings{}, fmt.Errorf("invalid config.toml: %w", err)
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

type rawConfig struct {
	Cache     *rawCacheConfig              `toml:"cache"`
	Providers map[string]rawProviderConfig `toml:"providers"`
}

type rawCacheConfig struct {
	DirectoryListings *rawDirectoryListings `toml:"directory_listings"`
}

type rawDirectoryListings struct {
	TTL        *float64 `toml:"ttl"`
	EmptyTTL   *float64 `toml:"empty_ttl"`
	MaxEntries *int     `toml:"max_entries"`
}

type rawProviderConfig struct {
	Rename *rawRenamePolicy `toml:"rename"`
}

type rawRenamePolicy struct {
	MaxConcurrency *int    `toml:"max_concurrency"`
	MinInterval    *string `toml:"min_interval"`
}

func readConfig(path string, writeDefaults map[string]scheduler.Limits) (CacheSettings, map[string]scheduler.Limits, error) {
	cache := CacheSettings{TTL: 600, EmptyTTL: 30, MaxEntries: 64}
	writes := make(map[string]scheduler.Limits, len(writeDefaults))
	maps.Copy(writes, writeDefaults)

	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cache, writes, nil
	}
	if err != nil {
		return CacheSettings{}, nil, err
	}

	var raw rawConfig
	decoder := toml.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return CacheSettings{}, nil, err
	}

	if raw.Cache != nil && raw.Cache.DirectoryListings != nil {
		if err := applyDirectoryListings(&cache, raw.Cache.DirectoryListings); err != nil {
			return CacheSettings{}, nil, err
		}
	}
	if err := applyProviderConfigs(writes, raw.Providers); err != nil {
		return CacheSettings{}, nil, err
	}
	return cache, writes, nil
}

func applyDirectoryListings(cache *CacheSettings, raw *rawDirectoryListings) error {
	if raw.TTL != nil {
		if err := validatePositiveSeconds("ttl", *raw.TTL); err != nil {
			return err
		}
		cache.TTL = *raw.TTL
	}
	if raw.EmptyTTL != nil {
		if err := validatePositiveSeconds("empty_ttl", *raw.EmptyTTL); err != nil {
			return err
		}
		cache.EmptyTTL = *raw.EmptyTTL
	}
	if raw.MaxEntries != nil {
		if *raw.MaxEntries <= 0 {
			return errors.New("cache.directory_listings.max_entries must be a positive integer")
		}
		cache.MaxEntries = *raw.MaxEntries
	}
	return nil
}

func validatePositiveSeconds(field string, value float64) error {
	if value <= 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return fmt.Errorf("cache.directory_listings.%s must be a positive finite number", field)
	}
	return nil
}

func applyProviderConfigs(writes map[string]scheduler.Limits, providers map[string]rawProviderConfig) error {
	for provider, cfg := range providers {
		policy, known := writes[provider]
		if !known {
			return fmt.Errorf("unknown provider %q", provider)
		}
		if cfg.Rename == nil {
			continue
		}
		if cfg.Rename.MaxConcurrency != nil {
			if *cfg.Rename.MaxConcurrency <= 0 {
				return fmt.Errorf("providers.%s.rename.max_concurrency must be a positive integer", provider)
			}
			policy.MaxConcurrency = *cfg.Rename.MaxConcurrency
		}
		if cfg.Rename.MinInterval != nil {
			interval, err := time.ParseDuration(*cfg.Rename.MinInterval)
			if err != nil || interval < 0 {
				return fmt.Errorf("providers.%s.rename.min_interval must be a non-negative duration string", provider)
			}
			policy.MinInterval = interval
		}
		writes[provider] = policy
	}
	return nil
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
