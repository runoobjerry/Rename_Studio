//go:build windows

package local

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

func TestWindowsDirectoryJunctionIsListedAsNonRenamableAndRejected(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "child.txt"), []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(root, "junction")
	out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, target).CombinedOutput()
	if err != nil {
		t.Skipf("directory junction creation not permitted in this environment: %v (%s)", err, out)
	}

	driver := mustNewDriver(t, root)
	ctx := context.Background()

	items, err := driver.ListFiles(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	var jItem *storage.FileItem
	for i := range items {
		if items[i].Name == "junction" {
			jItem = &items[i]
			break
		}
	}
	if jItem == nil {
		t.Fatalf("expected junction in directory listing, got %+v", items)
	}
	if jItem.IsDirectory || jItem.CanRename == nil || *jItem.CanRename {
		t.Fatalf("junction must be non-directory and non-renamable: %+v", *jItem)
	}

	for _, call := range []func() error{
		func() error { _, e := driver.ListFiles(ctx, "junction"); return e },
		func() error { _, e := driver.GetMetadata(ctx, "junction"); return e },
		func() error { _, e := driver.Rename(ctx, "junction", "renamed"); return e },
		func() error { _, e := driver.GetMetadata(ctx, "junction/child.txt"); return e },
		func() error { _, e := driver.Rename(ctx, "junction/child.txt", "renamed.txt"); return e },
	} {
		fe := assertFaultCode(t, call(), fault.Validation)
		if fe.Details["reason"] != "SYMBOLIC_LINK_UNSUPPORTED" {
			t.Fatalf("expected SYMBOLIC_LINK_UNSUPPORTED, got %#v", fe.Details)
		}
	}

	// Existing junction cannot be overwritten as a rename target.
	if err := os.WriteFile(filepath.Join(root, "source.txt"), []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = driver.Rename(ctx, "source.txt", "junction")
	assertFaultCode(t, err, fault.RenameConflict)

	if data, err := os.ReadFile(filepath.Join(target, "child.txt")); err != nil || string(data) != "unchanged" {
		t.Fatalf("target child changed: %q %v", data, err)
	}
}

func TestWindowsFileInUseReturnsProviderErrorWithWinError32(t *testing.T) {
	root := t.TempDir()
	lockedPath := filepath.Join(root, "locked.txt")
	if err := os.WriteFile(lockedPath, []byte("busy"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Open the file without FILE_SHARE_DELETE to simulate an active lock (e.g. Excel/Word).
	p, err := windows.UTF16PtrFromString(lockedPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ, // no FILE_SHARE_DELETE
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)

	driver := mustNewDriver(t, root)
	_, err = driver.Rename(context.Background(), "locked.txt", "renamed.txt")
	fe := assertFaultCode(t, err, fault.Provider)
	if fe.Message != "Local file is in use" || fe.Details["winerror"] != int(windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("expected Local file is in use with winerror=32, got %+v", fe)
	}

	// Invalid name check still happens before failing on sharing violation.
	_, err = driver.Rename(context.Background(), "locked.txt", "bad?.txt")
	assertFaultCode(t, err, fault.Validation)

	// Same-name no-op succeeds even while file is open.
	item, err := driver.Rename(context.Background(), "locked.txt", "locked.txt")
	if err != nil || item.ID != "locked.txt" {
		t.Fatalf("same-name rename on open file should succeed: %+v %v", item, err)
	}
}
