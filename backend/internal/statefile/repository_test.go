package statefile

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

func TestLoadMissingFileReturnsNil(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	repo := New(path, nil)
	state, err := repo.Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if state != nil {
		t.Fatalf("expected nil state, got %+v", state)
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("missing state file should not be created on load")
	}
}

func TestPythonV3SampleRoundTripAndOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	sample := `{
  "schema_version": 3,
  "preferences": {
    "language": "zh-CN",
    "theme": "dark",
    "compact_rule_editor": true,
    "cloud_default_locations": {
      "cloud-1": {
        "account_id": "acc-1",
        "location": {
          "kind": "id",
          "value": "folder-a"
        }
      },
      "cloud-2": {
        "account_id": "acc-2",
        "location": {
          "kind": "root"
        }
      },
      "local-path": {
        "account_id": "acc-3",
        "location": {
          "kind": "path",
          "value": "照片\\旅行/"
        }
      }
    }
  },
  "connections": {
    "default-local": {
      "storage_id": "default-local",
      "provider_type": "local",
      "name": "Local Files",
      "config": {
        "root_path": "C:\\Files"
      },
      "revision": 2,
      "credentials": {}
    },
    "cloud-1": {
      "storage_id": "cloud-1",
      "provider_type": "google_drive",
      "name": "A & B <工作>",
      "config": {
        "client_id": "client-123"
      },
      "revision": 4,
      "credentials": {
        "client_secret": "fixture-secret",
        "refresh_token": "fixture-refresh",
        "account_id": "acc-1",
        "account_display_name": "Tester",
        "account_email": "tester@example.com"
      }
    },
    "cloud-2": {
      "storage_id": "cloud-2",
      "provider_type": "onedrive",
      "name": "OneDrive",
      "config": {
        "client_id": null
      },
      "revision": 1,
      "credentials": {}
    }
  }
}`
	if err := os.WriteFile(path, []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}

	repo := New(path, nil)
	loaded, err := repo.Load()
	if err != nil {
		t.Fatalf("load failed: %v", err)
	}
	if loaded == nil {
		t.Fatal("expected state")
	}
	wantOrder := []string{"default-local", "cloud-1", "cloud-2"}
	if !reflect.DeepEqual(loaded.ConnectionOrder, wantOrder) {
		t.Fatalf("order mismatch: got %v want %v", loaded.ConnectionOrder, wantOrder)
	}
	if loaded.Preferences.CloudDefaultLocations["local-path"].Location != storage.PathLocation("照片/旅行") {
		t.Fatalf("path location not normalized: %+v", loaded.Preferences.CloudDefaultLocations["local-path"])
	}
	if loaded.Connections["cloud-2"].Config["client_id"] != nil {
		t.Fatalf("expected nil client_id, got %#v", loaded.Connections["cloud-2"].Config["client_id"])
	}

	outPath := filepath.Join(t.TempDir(), "nested", "settings.json")
	outRepo := New(outPath, nil)
	if err := outRepo.Save(*loaded); err != nil {
		t.Fatalf("save failed: %v", err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `"A & B <工作>"`) {
		t.Fatalf("expected unescaped UTF-8 JSON without HTML escaping, got:\n%s", text)
	}
	connStart := strings.Index(text, `"connections": {`)
	if connStart < 0 {
		t.Fatalf("missing connections object in serialized JSON:\n%s", text)
	}
	connSection := text[connStart:]
	idxDefault := strings.Index(connSection, `"default-local": {`)
	idxCloud1 := strings.Index(connSection, `"cloud-1": {`)
	idxCloud2 := strings.Index(connSection, `"cloud-2": {`)
	if idxDefault < 0 || idxCloud1 <= idxDefault || idxCloud2 <= idxCloud1 {
		t.Fatalf("connection order not preserved in serialized JSON:\n%s", text)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(outPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected 0600 permissions, got %o", perm)
		}
	}

	reloaded, err := outRepo.Load()
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if !reflect.DeepEqual(reloaded, loaded) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", reloaded, loaded)
	}
}

func TestLoadRejectsInvalidPayloadsWithoutModifyingFile(t *testing.T) {
	cases := []struct {
		name    string
		payload string
	}{
		{"invalid_json", `{`},
		{"trailing_json", `{"schema_version":3,"connections":{}} {}`},
		{"missing_connections", `{"schema_version":3}`},
		{"null_connections", `{"schema_version":3,"connections":null}`},
		{"wrong_schema_version", `{"schema_version":2,"connections":{}}`},
		{"float_schema_version", `{"schema_version":3.0,"connections":{}}`},
		{"extra_top_field", `{"schema_version":3,"connections":{},"extra":1}`},
		{"key_mismatch", `{"schema_version":3,"connections":{"a":{"storage_id":"b","provider_type":"local","name":"A","config":{}}}}`},
		{"revision_zero", `{"schema_version":3,"connections":{"a":{"storage_id":"a","provider_type":"local","name":"A","config":{},"revision":0}}}`},
		{"extra_connection_field", `{"schema_version":3,"connections":{"a":{"storage_id":"a","provider_type":"local","name":"A","config":{},"enabled":true}}}`},
		{"non_string_credential", `{"schema_version":3,"connections":{"a":{"storage_id":"a","provider_type":"local","name":"A","config":{},"credentials":{"k":123}}}}`},
		{"null_preferences", `{"schema_version":3,"preferences":null,"connections":{}}`},
		{"invalid_theme", `{"schema_version":3,"preferences":{"theme":"sepia"},"connections":{}}`},
		{"invalid_language", `{"schema_version":3,"preferences":{"language":"en_US"},"connections":{}}`},
		{"non_bool_compact", `{"schema_version":3,"preferences":{"compact_rule_editor":"true"},"connections":{}}`},
		{"dotdot_path_location", `{"schema_version":3,"preferences":{"cloud_default_locations":{"c":{"account_id":"a","location":{"kind":"path","value":"../x"}}}},"connections":{}}`},
		{"root_with_value", `{"schema_version":3,"preferences":{"cloud_default_locations":{"c":{"account_id":"a","location":{"kind":"root","value":"x"}}}},"connections":{}}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(path, []byte(tc.payload), 0o600); err != nil {
				t.Fatal(err)
			}
			repo := New(path, nil)
			_, err := repo.Load()
			var fe *fault.Error
			if !errors.As(err, &fe) || fe.Code != fault.Provider {
				t.Fatalf("expected PROVIDER_ERROR, got %v", err)
			}
			got, readErr := os.ReadFile(path)
			if readErr != nil || string(got) != tc.payload {
				t.Fatalf("corrupt state file was modified")
			}
		})
	}
}

func TestSaveFailureCleansUpTempFile(t *testing.T) {
	dir := t.TempDir()
	// Make target path an existing directory so atomic replace fails.
	target := filepath.Join(dir, "settings.json")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	repo := New(target, nil)
	err := repo.Save(storage.State{
		SchemaVersion:   storage.StateSchemaVersion,
		Preferences:     storage.DefaultPreferences(),
		Connections:     map[string]storage.Record{},
		ConnectionOrder: []string{},
	})
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.Provider {
		t.Fatalf("expected PROVIDER_ERROR on save failure, got %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("temporary file was not cleaned up: %s", entry.Name())
		}
	}
}
