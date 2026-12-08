package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

func TestLocalRenameReservationsCheckNestedRoots(t *testing.T) {
	reg, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	root := filepath.Join(workspace, "root")
	nested := filepath.Join(root, "nested")
	unrelated := filepath.Join(workspace, "unrelated")
	for _, dir := range []string{nested, unrelated} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mgr, err := storage.Bootstrap(reg, statefile.New(filepath.Join(workspace, "settings.json"), nil), root, storage.ManagerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	reserve := func(id string) (*storage.ExecutionGuard, error) {
		t.Helper()
		guard, err := mgr.AcquireExecution(id, 1)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(guard.Release)
		return guard, guard.ReserveRename("item", nil)
	}
	_, err = reserve(storage.DefaultConnectionID)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{root, nested, unrelated} {
		conn, err := mgr.Create(storage.CreateRequest{
			ProviderType: "local", Name: filepath.Base(path),
			Config: map[string]any{"root_path": path},
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = reserve(conn.StorageID)
		if path == unrelated {
			if err != nil {
				t.Fatalf("unrelated root should be admitted: %v", err)
			}
		} else {
			var fe *fault.Error
			if !errors.As(err, &fe) || fe.Code != fault.StorageBusy {
				t.Fatalf("expected overlapping root to be busy, got %v", err)
			}
		}
	}
}

func TestBuiltinRegistryCapabilities(t *testing.T) {
	reg, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	defs := reg.Definitions()
	if len(defs) != 4 {
		t.Fatalf("expected 4 builtin providers, got %d", len(defs))
	}
	if defs[0].ProviderType != "local" || defs[1].ProviderType != "onedrive" ||
		defs[2].ProviderType != "google_drive" || defs[3].ProviderType != "baidu_netdisk" {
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
	baiduDef, err := reg.Definition("baidu_netdisk")
	if err != nil || !baiduDef.CacheDirectories || !baiduDef.AcceptsClientSecret || !baiduDef.Info.BrowserAuth ||
		baiduDef.Info.BrowserNavigation != nil || baiduDef.AuthFactory == nil || baiduDef.DriverFactory == nil {
		t.Fatalf("unexpected baidu_netdisk definition: %+v %v", baiduDef, err)
	}

	limits := DefaultWriteLimits()
	if len(limits) != len(defs) {
		t.Fatalf("expected %d default write limits, got %d", len(defs), len(limits))
	}
	if limits["local"].MaxConcurrency != 10 || limits["local"].MinInterval != 0 ||
		limits["onedrive"].MaxConcurrency != 2 || limits["onedrive"].MinInterval != 200*time.Millisecond ||
		limits["google_drive"].MaxConcurrency != 4 || limits["google_drive"].MinInterval != 100*time.Millisecond ||
		limits["baidu_netdisk"].MaxConcurrency != 2 || limits["baidu_netdisk"].MinInterval != 300*time.Millisecond {
		t.Fatalf("unexpected DefaultWriteLimits: %+v", limits)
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
	bdInfo, err := mgr.Create(storage.CreateRequest{
		ProviderType: "baidu_netdisk",
		Name:         "Baidu Netdisk",
		Config:       map[string]any{"client_id": "bd-client"},
		ClientSecret: &secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	if odInfo.HasClientSecret || !gdInfo.HasClientSecret || !bdInfo.HasClientSecret {
		t.Fatalf("unexpected secret flags: od=%v gd=%v bd=%v", odInfo.HasClientSecret, gdInfo.HasClientSecret, bdInfo.HasClientSecret)
	}

	// Acquire all four drivers through the same storage.Driver interface and verify provider-specific contracts.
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
	bdLease, err := mgr.AcquireDriver(bdInfo.StorageID)
	if err != nil {
		t.Fatal(err)
	}
	defer bdLease.Release()

	localDrv := localLease.Driver()
	odDrv := odLease.Driver()
	gdDrv := gdLease.Driver()
	bdDrv := bdLease.Driver()

	// Name normalization: local, OneDrive, and Baidu Netdisk fold case; Google Drive preserves case sensitivity.
	if localDrv.NormalizeName("Report.TXT") != localDrv.NormalizeName("report.txt") {
		t.Fatal("local should normalize case-insensitively")
	}
	if odDrv.NormalizeName("Report.TXT") != odDrv.NormalizeName("report.txt") {
		t.Fatal("onedrive should normalize case-insensitively")
	}
	if bdDrv.NormalizeName("Report.TXT") != bdDrv.NormalizeName("report.txt") {
		t.Fatal("baidu_netdisk should normalize case-insensitively")
	}
	if gdDrv.NormalizeName("Report.TXT") == gdDrv.NormalizeName("report.txt") {
		t.Fatal("google_drive should preserve case sensitivity")
	}

	// Target name policy: Google Drive allows slashes and Windows reserved names; OneDrive/local reject them.
	sampleFile := storage.FileItem{ID: "item-1", Name: "old.txt", Path: "old.txt"}
	if localDrv.ValidateTargetName(sampleFile, "CON") == nil || odDrv.ValidateTargetName(sampleFile, "CON") == nil {
		t.Fatal("local and onedrive should reject reserved name CON")
	}
	if gdDrv.ValidateTargetName(sampleFile, "CON") != nil || gdDrv.ValidateTargetName(sampleFile, "a/b") != nil {
		t.Fatal("google_drive should permit CON and slashes in titles")
	}
	if bdDrv.ValidateTargetName(sampleFile, "a/b") == nil {
		t.Fatal("baidu_netdisk should reject slashes in filenames")
	}

	// ID-addressed cloud providers reject PathLocation; path-addressed Baidu Netdisk rejects IDLocation.
	for _, drv := range []storage.Driver{odDrv, gdDrv} {
		_, err := drv.ReadDirectory(context.Background(), storage.PathLocation("folder"), storage.DirectoryReadOptions{})
		var fe *fault.Error
		if !errors.As(err, &fe) || fe.Code != fault.Validation {
			t.Fatalf("%s should reject PathLocation with VALIDATION_ERROR, got %v", drv.ProviderType(), err)
		}
	}
	if _, err := bdDrv.ReadDirectory(context.Background(), storage.IDLocation("123"), storage.DirectoryReadOptions{}); err == nil {
		t.Fatal("baidu_netdisk should reject IDLocation")
	} else if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.Validation {
		t.Fatalf("baidu_netdisk should reject IDLocation with VALIDATION_ERROR, got %v", err)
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
	for _, providerType := range []string{"onedrive", "google_drive", "baidu_netdisk"} {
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
