package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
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
	if err != nil || localDef.CacheDirectories || localDef.AcceptsClientSecret || !localDef.Info.LocalPicker || localDef.DriverFactory == nil {
		t.Fatalf("unexpected local definition: %+v %v", localDef, err)
	}
	oneDriveDef, err := reg.Definition("onedrive")
	if err != nil || !oneDriveDef.CacheDirectories || oneDriveDef.AcceptsClientSecret || !oneDriveDef.Info.BrowserAuth ||
		oneDriveDef.AuthFactory == nil || oneDriveDef.DriverFactory == nil {
		t.Fatalf("unexpected onedrive definition: %+v %v", oneDriveDef, err)
	}
	googleDef, err := reg.Definition("google_drive")
	if err != nil || !googleDef.CacheDirectories || !googleDef.AcceptsClientSecret || !googleDef.Info.BrowserAuth ||
		googleDef.AuthFactory == nil || googleDef.DriverFactory == nil {
		t.Fatalf("unexpected google_drive definition: %+v %v", googleDef, err)
	}
}

func TestUnifiedInterfacesAccommodateProviderDifferences(t *testing.T) {
	reg, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	root := filepath.Join(tmp, "files")
	mgr, err := storage.Bootstrap(reg, statefile.New(filepath.Join(tmp, "settings.json"), nil), root, storage.ManagerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close(context.Background()) }()

	// OneDrive rejects client_secret; Google Drive accepts and isolates it.
	secret := "fixture-client-secret"
	if _, err := mgr.Create(storage.CreateRequest{
		ProviderType: "onedrive",
		Name:         "OneDrive Secret Rejected",
		Config:       map[string]any{"client_id": "od-client"},
		ClientSecret: &secret,
	}); err == nil {
		t.Fatal("expected OneDrive to reject client_secret")
	}

	odInfo, err := mgr.Create(storage.CreateRequest{
		ProviderType: "onedrive",
		Name:         "OneDrive",
		Config:       map[string]any{"client_id": "od-client"},
	})
	if err != nil {
		t.Fatal(err)
	}
	gdInfo, err := mgr.Create(storage.CreateRequest{
		ProviderType: "google_drive",
		Name:         "Google Drive",
		Config:       map[string]any{"client_id": "gd-client"},
		ClientSecret: &secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	if odInfo.HasClientSecret || !gdInfo.HasClientSecret {
		t.Fatalf("unexpected secret flags: od=%v gd=%v", odInfo.HasClientSecret, gdInfo.HasClientSecret)
	}

	// Acquire all three drivers through the same storage.Driver interface and verify provider-specific contracts.
	localLease, err := mgr.AcquireDriver(storage.DefaultConnectionID)
	if err != nil {
		t.Fatal(err)
	}
	defer localLease.Release()
	odLease, err := mgr.AcquireDriver(odInfo.StorageID)
	if err != nil {
		t.Fatal(err)
	}
	defer odLease.Release()
	gdLease, err := mgr.AcquireDriver(gdInfo.StorageID)
	if err != nil {
		t.Fatal(err)
	}
	defer gdLease.Release()

	localDrv := localLease.Driver()
	odDrv := odLease.Driver()
	gdDrv := gdLease.Driver()

	// Execution limits vary by provider protocol ceilings.
	if localDrv.ExecutionLimits() != (storage.ExecutionLimits{BatchSize: 20, Concurrency: 1}) {
		t.Fatalf("unexpected local limits: %+v", localDrv.ExecutionLimits())
	}
	if odDrv.ExecutionLimits() != (storage.ExecutionLimits{BatchSize: 20, Concurrency: 2}) {
		t.Fatalf("unexpected onedrive limits: %+v", odDrv.ExecutionLimits())
	}
	if gdDrv.ExecutionLimits() != (storage.ExecutionLimits{BatchSize: 40, Concurrency: 2}) {
		t.Fatalf("unexpected google_drive limits: %+v", gdDrv.ExecutionLimits())
	}

	// Name normalization: local and OneDrive fold case, Google Drive preserves case sensitivity.
	if localDrv.NormalizeName("Report.TXT") != localDrv.NormalizeName("report.txt") {
		t.Fatal("local should normalize case-insensitively")
	}
	if odDrv.NormalizeName("Report.TXT") != odDrv.NormalizeName("report.txt") {
		t.Fatal("onedrive should normalize case-insensitively")
	}
	if gdDrv.NormalizeName("Report.TXT") == gdDrv.NormalizeName("report.txt") {
		t.Fatal("google_drive should preserve case sensitivity")
	}

	// Target name policy: Google Drive allows slashes and Windows reserved names; OneDrive/local reject them.
	sampleFile := storage.FileItem{ID: "item-1", Name: "old.txt"}
	if localDrv.ValidateTargetName(sampleFile, "CON") == nil || odDrv.ValidateTargetName(sampleFile, "CON") == nil {
		t.Fatal("local and onedrive should reject reserved name CON")
	}
	if gdDrv.ValidateTargetName(sampleFile, "CON") != nil || gdDrv.ValidateTargetName(sampleFile, "a/b") != nil {
		t.Fatal("google_drive should permit CON and slashes in titles")
	}

	// Cloud providers reject PathLocation before touching network; local accepts it.
	for _, drv := range []storage.Driver{odDrv, gdDrv} {
		_, err := drv.ReadDirectory(context.Background(), storage.PathLocation("folder"), storage.DirectoryReadOptions{})
		var fe *fault.Error
		if !errors.As(err, &fe) || fe.Code != fault.Validation {
			t.Fatalf("%s should reject PathLocation with VALIDATION_ERROR, got %v", drv.ProviderType(), err)
		}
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

func TestLocalDriverThroughStorageManagerUnifiedInterface(t *testing.T) {
	reg, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	root := filepath.Join(tmp, "files")
	mgr, err := storage.Bootstrap(reg, statefile.New(filepath.Join(tmp, "settings.json"), nil), root, storage.ManagerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close(context.Background()) }()

	if err := os.WriteFile(filepath.Join(root, "photo.jpg"), []byte("img"), 0o600); err != nil {
		t.Fatal(err)
	}

	lease, err := mgr.AcquireDriver(storage.DefaultConnectionID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()

	drv := lease.Driver()
	if drv.ProviderType() != "local" {
		t.Fatalf("expected local driver, got %q", drv.ProviderType())
	}
	listing, err := drv.ReadDirectory(context.Background(), storage.RootLocation(), storage.DirectoryReadOptions{})
	if err != nil || len(listing.Items) != 1 || listing.Items[0].ID != "photo.jpg" {
		t.Fatalf("unexpected listing through unified driver: %+v %v", listing, err)
	}
	renamed, err := drv.RenameSingle(context.Background(), "photo.jpg", "vacation.jpg")
	if err != nil || renamed.ID != "vacation.jpg" {
		t.Fatalf("rename through unified driver failed: %+v %v", renamed, err)
	}
}
