package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/rename/scheduler"
)

func clearConfigEnv(t *testing.T) {
	t.Helper()
	// Isolate the five supported settings, including Windows case aliases.
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "APP_NAME", "LOCAL_STORAGE_ROOT", "STORAGE_STATE_FILE", "FRONTEND_ORIGIN", "STORAGE_REDIRECT_URI":
			t.Setenv(key, value)
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestSettings(t *testing.T) {
	parent := t.TempDir()
	backend := filepath.Join(parent, "backend")
	if err := os.Mkdir(backend, 0700); err != nil {
		t.Fatal(err)
	}
	clearConfigEnv(t)
	t.Setenv("LOCAL_STORAGE_ROOT", "missing")
	writeDefaults := map[string]scheduler.Limits{
		"local":        {MaxConcurrency: 10},
		"onedrive":     {MaxConcurrency: 2, MinInterval: 200 * time.Millisecond},
		"google_drive": {MaxConcurrency: 4, MinInterval: 100 * time.Millisecond},
	}
	cfg, err := Load(backend, writeDefaults)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(backend)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AppName != "Rename_Studio" || cfg.LocalStorageRoot != filepath.Join(resolved, "missing") ||
		cfg.StorageStateFile != filepath.Join(backend, "settings.json") || cfg.FrontendOrigin != "http://localhost:5173" ||
		cfg.StorageRedirectURI != "http://localhost:8000/auth/storage/callback" || cfg.DirectoryListings != (CacheSettings{600, 30, 64}) {
		t.Fatalf("defaults: %+v", cfg)
	}
	if cfg.RenameWrites["local"].MaxConcurrency != 10 || cfg.RenameWrites["onedrive"].MinInterval != 200*time.Millisecond ||
		cfg.RenameWrites["google_drive"].MaxConcurrency != 4 {
		t.Fatalf("provider write defaults: %+v", cfg.RenameWrites)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(parent, ".env"), "APP_NAME=root\nSTORAGE_REDIRECT_URI=http://parent.test/callback\nFRONTEND_ORIGIN=http://root.test\n")
	write(filepath.Join(backend, ".env"), "export app_name='backend name' # comment\nFRONTEND_ORIGIN=http://backend.test\n")
	configPath := filepath.Join(backend, "config.toml")
	write(configPath, "[cache.directory_listings]\nttl=12\nempty_ttl=0.25\nmax_entries=3\n\n[providers.onedrive.rename]\nmax_concurrency=6\n")
	t.Setenv("FRONTEND_ORIGIN", "http://env.test")
	cfg, err = Load(backend, writeDefaults)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AppName != "backend name" || cfg.FrontendOrigin != "http://env.test" ||
		cfg.StorageRedirectURI != "http://parent.test/callback" || cfg.DirectoryListings != (CacheSettings{12, 0.25, 3}) {
		t.Fatalf("overrides: %+v", cfg)
	}
	if _, err := os.Stat(cfg.StorageStateFile); !os.IsNotExist(err) {
		t.Fatalf("loading config touched state: %v", err)
	}
	if policy := cfg.RenameWrites["onedrive"]; policy.MaxConcurrency != 6 || policy.MinInterval != 200*time.Millisecond {
		t.Fatalf("partial provider override: %+v", policy)
	}
	write(configPath, "[providers.onedrive.rename]\nmin_interval=\"-1ms\"\n")
	if _, err := Load(backend, writeDefaults); err == nil || !strings.Contains(err.Error(), "config.toml") ||
		!strings.Contains(err.Error(), "onedrive") || !strings.Contains(err.Error(), "rename.min_interval") {
		t.Fatalf("expected file, provider, and field in config error, got %v", err)
	}
}

func TestLoadStandalone(t *testing.T) {
	clearConfigEnv(t)
	parent := t.TempDir()
	dataDir := filepath.Join(parent, "release")
	if err := os.Mkdir(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	localRoot := filepath.Join(dataDir, "files")
	if err := os.Mkdir(localRoot, 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(parent, ".env"), "APP_NAME=parent-ignored\nLOCAL_STORAGE_ROOT=parent-ignored\n")
	write(filepath.Join(dataDir, ".env"), "APP_NAME=ReleaseApp\nFRONTEND_ORIGIN=http://localhost:5173\nSTORAGE_REDIRECT_URI=http://other.test/cb\nLOCAL_STORAGE_ROOT="+localRoot+"\n")

	cfg, err := LoadStandalone(dataDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(localRoot)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AppName != "ReleaseApp" || cfg.LocalStorageRoot != resolvedRoot ||
		cfg.StorageStateFile != filepath.Join(dataDir, "settings.json") ||
		cfg.FrontendOrigin != StandaloneOrigin || cfg.StorageRedirectURI != StandaloneRedirectURI {
		t.Fatalf("standalone config: %+v", cfg)
	}
}

func TestDotenvValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	data := "BASE=drive\r\nSTORAGE_STATE_FILE=C:\\Users\\test\\settings.json # note\r\n" +
		"REF=\"\u0024{BASE}/\u0024{PHASE02_UNSET:-fallback}\"\nEMPTY=\nQUOTED=' first\nsecond '\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	env, err := readEnv(path)
	if err != nil {
		t.Fatal(err)
	}
	if env["STORAGE_STATE_FILE"] != `C:\Users\test\settings.json` || env["REF"] != "drive/fallback" ||
		env["QUOTED"] != " first\nsecond " {
		t.Fatalf("parsed values: %v", env)
	}
	if v, ok := env["EMPTY"]; !ok || v != "" {
		t.Fatal("explicit empty value lost")
	}
}

func TestInvalidConfig(t *testing.T) {
	writeDefaults := map[string]scheduler.Limits{
		"onedrive": {MaxConcurrency: 2, MinInterval: 200 * time.Millisecond},
	}
	for _, contents := range []string{
		"[", "[other]", "cache = true", "providers = true",
		"[directory_listings]", "[cache.other]", "[cache]\ndirectory_listings = true",
		"[cache.directory_listings]\nunknown=1",
		"[cache.directory_listings]\nmax_entries=1.2", "[cache.directory_listings]\nmax_entries=true",
		"[cache.directory_listings]\nttl=nan", "[cache.directory_listings]\nempty_ttl=inf",
		"[cache.directory_listings]\nttl=0", "[cache.directory_listings]\nmax_entries=0",
		"[cache.directory_listings]\nttl='1'",
		"[providers.unknown.rename]\nmax_concurrency=1", "[providers]\nonedrive = true",
		"[providers.onedrive.other]\nmax_concurrency=1", "[providers.onedrive]\nrename = true",
		"[providers.onedrive.rename]\nmax_concurrency=0", "[providers.onedrive.rename]\nmax_concurrency=1.5",
		"[providers.onedrive.rename]\nmin_interval=100", "[providers.onedrive.rename]\nmin_interval='-1ms'",
		"[providers.onedrive.rename]\nmin_interval='invalid'", "[providers.onedrive.rename]\nunknown=1",
	} {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := readConfig(path, writeDefaults); err == nil {
			t.Errorf("accepted %q", contents)
		}
	}
}
