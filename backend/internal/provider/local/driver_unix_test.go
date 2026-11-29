//go:build !windows

package local

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

func TestUnixReadOnlyParentDirectoryReturnsPermissionDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores POSIX directory write permission bits")
	}
	root := t.TempDir()
	sub := filepath.Join(root, "readonly")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "file.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sub, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })

	driver := mustNewDriver(t, root)
	_, err := driver.Rename(context.Background(), "readonly/file.txt", "renamed.txt")
	assertFaultCode(t, err, fault.PermissionDenied)

	if data, err := os.ReadFile(filepath.Join(sub, "file.txt")); err != nil || string(data) != "keep" {
		t.Fatalf("file was modified despite permission error: %q %v", data, err)
	}
}

func TestDarwinNormalizationOnlyRename(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS APFS/HFS+ normalization test runs only on darwin")
	}
	root := t.TempDir()
	nfdName := "cafe\u0301.txt"
	nfcUpper := "CAF\u00c9.txt"
	if err := os.WriteFile(filepath.Join(root, nfdName), []byte("coffee"), 0o600); err != nil {
		t.Fatal(err)
	}
	driver := mustNewDriver(t, root)
	renamed, err := driver.Rename(context.Background(), nfdName, nfcUpper)
	if err != nil {
		t.Fatalf("macOS NFD->NFC case rename failed: %v", err)
	}
	if renamed.Name != nfcUpper {
		t.Fatalf("expected %q, got %q", nfcUpper, renamed.Name)
	}
	if data, err := os.ReadFile(filepath.Join(root, nfcUpper)); err != nil || string(data) != "coffee" {
		t.Fatalf("content mismatch after macOS rename: %q %v", data, err)
	}
}
