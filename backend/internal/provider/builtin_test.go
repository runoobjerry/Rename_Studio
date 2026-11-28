package provider

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

func TestBuiltinRegistryCapabilities(t *testing.T) {
	reg, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	defs := reg.Definitions()
	if len(defs) != 3 {
		t.Fatalf("expected 3 builtin providers, got %d", len(defs))
	}
	if defs[0].ProviderType != "local" || defs[1].ProviderType != "onedrive" || defs[2].ProviderType != "google_drive" {
		t.Fatalf("unexpected provider order: %+v", defs)
	}

	localDef, err := reg.Definition("local")
	if err != nil || localDef.CacheDirectories || localDef.AcceptsClientSecret || !localDef.Info.LocalPicker {
		t.Fatalf("unexpected local definition: %+v %v", localDef, err)
	}
	oneDriveDef, err := reg.Definition("onedrive")
	if err != nil || !oneDriveDef.CacheDirectories || oneDriveDef.AcceptsClientSecret || !oneDriveDef.Info.BrowserAuth {
		t.Fatalf("unexpected onedrive definition: %+v %v", oneDriveDef, err)
	}
	googleDef, err := reg.Definition("google_drive")
	if err != nil || !googleDef.CacheDirectories || !googleDef.AcceptsClientSecret || !googleDef.Info.BrowserAuth {
		t.Fatalf("unexpected google_drive definition: %+v %v", googleDef, err)
	}
}

func TestLocalConfigValidation(t *testing.T) {
	reg, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := reg.ValidateConfig("local", map[string]any{"root_path": root})
	if err != nil {
		t.Fatalf("valid local config rejected: %v", err)
	}
	if cfg["root_path"] != resolvedRoot {
		t.Fatalf("expected resolved root %q, got %#v", resolvedRoot, cfg["root_path"])
	}

	filePath := filepath.Join(root, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	invalidCases := []map[string]any{
		{},
		{"root_path": ""},
		{"root_path": filepath.Join(root, "missing")},
		{"root_path": filePath},
		{"root_path": 123},
		{"root_path": strings.Repeat("a", 4097)},
		{"root_path": root, "extra": true},
	}
	for _, input := range invalidCases {
		_, err := reg.ValidateConfig("local", input)
		var fe *fault.Error
		if !errors.As(err, &fe) || fe.Code != fault.Validation || fe.Details["provider"] != "local" {
			t.Fatalf("expected VALIDATION_ERROR for %#v, got %v", input, err)
		}
	}
}

func TestCloudConfigValidation(t *testing.T) {
	reg, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	for _, providerType := range []string{"onedrive", "google_drive"} {
		cfg, err := reg.ValidateConfig(providerType, map[string]any{})
		if err != nil || len(cfg) != 1 || cfg["client_id"] != nil {
			t.Fatalf("%s empty config: %#v %v", providerType, cfg, err)
		}
		cfg, err = reg.ValidateConfig(providerType, map[string]any{"client_id": "  app-123  "})
		if err != nil || cfg["client_id"] != "app-123" {
			t.Fatalf("%s trimmed client_id: %#v %v", providerType, cfg, err)
		}
		for _, bad := range []map[string]any{
			{"client_id": ""},
			{"client_id": "   "},
			{"client_id": strings.Repeat("a", 201)},
			{"client_id": 42},
			{"client_id": "ok", "extra": "nope"},
		} {
			_, err := reg.ValidateConfig(providerType, bad)
			var fe *fault.Error
			if !errors.As(err, &fe) || fe.Code != fault.Validation || fe.Details["provider"] != providerType {
				t.Fatalf("%s expected VALIDATION_ERROR for %#v, got %v", providerType, bad, err)
			}
		}
	}
}
