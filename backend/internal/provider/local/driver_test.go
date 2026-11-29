package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

func intPtr(v int) *int { return &v }

func mustNewDriver(t *testing.T, root string) *Driver {
	t.Helper()
	d, err := NewDriver(root)
	if err != nil {
		t.Fatalf("NewDriver(%q): %v", root, err)
	}
	return d
}

func assertFaultCode(t *testing.T, err error, code fault.Code) *fault.Error {
	t.Helper()
	var fe *fault.Error
	if !errors.As(err, &fe) {
		t.Fatalf("expected *fault.Error(%s), got %T (%v)", code, err, err)
	}
	if fe.Code != code {
		t.Fatalf("expected fault code %s, got %s (%s, details=%#v)", code, fe.Code, fe.Message, fe.Details)
	}
	return fe
}

func TestListsDirectoriesBeforeFilesAndMetadataShape(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "zeta.txt"), []byte("z"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "Folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "alpha.txt"), []byte("ab"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Folder", "nested.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	driver := mustNewDriver(t, root)
	ctx := context.Background()

	listing, err := driver.ReadDirectory(ctx, storage.RootLocation(), storage.DirectoryReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if listing.Provider != "local" || listing.Path != "" || listing.ParentPath != nil ||
		listing.Location == nil || listing.Location.Kind != storage.LocationRoot || listing.ParentLocation != nil {
		t.Fatalf("unexpected root listing header: %+v", listing)
	}

	var names []string
	for _, item := range listing.Items {
		names = append(names, item.Name)
	}
	if !reflect.DeepEqual(names, []string{"Folder", "alpha.txt", "zeta.txt"}) {
		t.Fatalf("unexpected item order: %v", names)
	}
	if !listing.Items[0].IsDirectory || listing.Items[0].Size != nil || listing.Items[0].CanRename == nil || !*listing.Items[0].CanRename {
		t.Fatalf("unexpected folder item: %+v", listing.Items[0])
	}
	if listing.Items[1].IsDirectory || listing.Items[1].Size == nil || *listing.Items[1].Size != 2 ||
		listing.Items[1].ModifiedAt == nil || listing.Items[1].Location == nil || listing.Items[1].Location.Value != "alpha.txt" ||
		listing.Items[1].ParentLocation == nil || listing.Items[1].ParentLocation.Kind != storage.LocationRoot {
		t.Fatalf("unexpected file item: %+v", listing.Items[1])
	}

	sub, err := driver.ListDirectory(ctx, storage.PathLocation("Folder"))
	if err != nil {
		t.Fatal(err)
	}
	if sub.Path != "Folder" || sub.ParentPath == nil || *sub.ParentPath != "" ||
		sub.ParentLocation == nil || sub.ParentLocation.Kind != storage.LocationRoot ||
		len(sub.Items) != 1 || sub.Items[0].ID != "Folder/nested.txt" || sub.Items[0].ParentPath != "Folder" {
		t.Fatalf("unexpected subdir listing: %+v", sub)
	}

	// Listing a regular file returns NOT_FOUND.
	_, err = driver.ListFiles(ctx, "alpha.txt")
	assertFaultCode(t, err, fault.NotFound)

	// Root metadata has empty ID and can_rename=false.
	rootMeta, err := driver.GetMetadata(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if rootMeta.ID != "" || !rootMeta.IsDirectory || rootMeta.CanRename == nil || *rootMeta.CanRename {
		t.Fatalf("unexpected root metadata: %+v", rootMeta)
	}

	// Batch metadata preserves order and normalizes backslashes.
	many, err := driver.GetMetadataMany(ctx, []string{`Folder\nested.txt`, "alpha.txt"})
	if err != nil || len(many) != 2 || many[0].ID != "Folder/nested.txt" || many[1].ID != "alpha.txt" {
		t.Fatalf("unexpected GetMetadataMany: %+v %v", many, err)
	}
}

func TestRejectsPathsOutsideRoot(t *testing.T) {
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "secret.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	driver := mustNewDriver(t, filepath.Join(parent, "root"))
	ctx := context.Background()

	outsidePaths := []string{
		"../",
		"../secret.txt",
		"sub/../../secret.txt",
		`..\secret.txt`,
		`C:\Windows\System32`,
		"C:/Windows/System32",
		`\\server\share\file.txt`,
	}
	for _, p := range outsidePaths {
		_, err := driver.ListFiles(ctx, p)
		fe := assertFaultCode(t, err, fault.Validation)
		if fe.Details["reason"] != "LOCATION_OUTSIDE_ROOT" {
			t.Fatalf("ListFiles(%q): expected LOCATION_OUTSIDE_ROOT, got %#v", p, fe.Details)
		}
		_, err = driver.GetMetadata(ctx, p)
		fe = assertFaultCode(t, err, fault.Validation)
		if fe.Details["reason"] != "LOCATION_OUTSIDE_ROOT" {
			t.Fatalf("GetMetadata(%q): expected LOCATION_OUTSIDE_ROOT, got %#v", p, fe.Details)
		}
		_, err = driver.Rename(ctx, p, "hijacked.txt")
		fe = assertFaultCode(t, err, fault.Validation)
		if fe.Details["reason"] != "LOCATION_OUTSIDE_ROOT" {
			t.Fatalf("Rename(%q): expected LOCATION_OUTSIDE_ROOT, got %#v", p, fe.Details)
		}
	}

	// NUL character in path is rejected.
	_, err := driver.GetMetadata(ctx, "bad\x00name.txt")
	fe := assertFaultCode(t, err, fault.Validation)
	if fe.Details["reason"] != "NAME_NULL_CHARACTER" {
		t.Fatalf("expected NAME_NULL_CHARACTER, got %#v", fe.Details)
	}

	// External file untouched.
	data, err := os.ReadFile(filepath.Join(parent, "secret.txt"))
	if err != nil || string(data) != "keep" {
		t.Fatalf("file outside root was modified: %q %v", data, err)
	}
}

func TestMissingFileReturnsNotFound(t *testing.T) {
	driver := mustNewDriver(t, t.TempDir())
	_, err := driver.GetMetadata(context.Background(), "missing.txt")
	fe := assertFaultCode(t, err, fault.NotFound)
	if fe.Details["file_id"] != "missing.txt" {
		t.Fatalf("expected file_id in details, got %#v", fe.Details)
	}
}

func TestValidatesWindowsCompatibleNames(t *testing.T) {
	driver := mustNewDriver(t, t.TempDir())
	cases := []struct {
		name  string
		valid bool
	}{
		{"episode 01.mp4", true},
		{"你好.txt", true},
		{"", false},
		{"CON.txt", false},
		{"bad?.txt", false},
		{"trailing. ", false},
		{strings.Repeat("a", 256), false},
	}
	for _, tc := range cases {
		got := driver.ValidateName(tc.name) == nil
		if got != tc.valid {
			t.Fatalf("ValidateName(%q) valid=%v, want %v", tc.name, got, tc.valid)
		}
	}
}

func TestRenameFileDirectorySameNameAndRootProtection(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "old.txt"), []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "old-folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "old-folder", "child.txt"), []byte("child"), 0o600); err != nil {
		t.Fatal(err)
	}

	driver := mustNewDriver(t, root)
	ctx := context.Background()

	// File rename stays in parent and updates ID.
	renamed, err := driver.Rename(ctx, "old.txt", "new.txt")
	if err != nil {
		t.Fatal(err)
	}
	if renamed.ID != "new.txt" || renamed.Name != "new.txt" || renamed.Path != "new.txt" || renamed.ParentPath != "" {
		t.Fatalf("unexpected renamed item: %+v", renamed)
	}
	if _, err := os.Stat(filepath.Join(root, "old.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old.txt still exists")
	}
	if data, err := os.ReadFile(filepath.Join(root, "new.txt")); err != nil || string(data) != "content" {
		t.Fatalf("new.txt content mismatch: %q %v", data, err)
	}

	// Same-name rename returns confirmed metadata without error.
	same, err := driver.RenameSingle(ctx, "new.txt", "new.txt")
	if err != nil || same.ID != "new.txt" || same.Path == nil || *same.Path != "new.txt" {
		t.Fatalf("same-name RenameSingle: %+v %v", same, err)
	}

	// Directory rename leaves children untouched.
	dirRenamed, err := driver.Rename(ctx, "old-folder", "new-folder")
	if err != nil {
		t.Fatal(err)
	}
	if !dirRenamed.IsDirectory || dirRenamed.ID != "new-folder" || dirRenamed.Size != nil {
		t.Fatalf("unexpected renamed dir: %+v", dirRenamed)
	}
	if data, err := os.ReadFile(filepath.Join(root, "new-folder", "child.txt")); err != nil || string(data) != "child" {
		t.Fatalf("child inside renamed dir changed: %q %v", data, err)
	}

	// Configured root cannot be renamed.
	_, err = driver.Rename(ctx, "", "renamed-root")
	fe := assertFaultCode(t, err, fault.Validation)
	if fe.Details["reason"] != "ROOT_RENAME_UNSUPPORTED" {
		t.Fatalf("expected ROOT_RENAME_UNSUPPORTED, got %#v", fe.Details)
	}

	// Invalid target name rejected with details.new_name and reason.
	_, err = driver.Rename(ctx, "new.txt", "CON.txt")
	fe = assertFaultCode(t, err, fault.Validation)
	if fe.Details["reason"] != "NAME_RESERVED_WINDOWS" || fe.Details["new_name"] != "CON.txt" {
		t.Fatalf("unexpected invalid name details: %#v", fe.Details)
	}
}

func TestRenameNeverOverwritesExistingFileDirOrHardLink(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "old.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "existing.txt"), []byte("keep-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "existing-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(root, "old.txt"), filepath.Join(root, "hardlink.txt")); err != nil {
		t.Fatalf("os.Link: %v", err)
	}

	driver := mustNewDriver(t, root)
	ctx := context.Background()

	for _, target := range []string{"existing.txt", "existing-dir", "hardlink.txt"} {
		_, err := driver.Rename(ctx, "old.txt", target)
		assertFaultCode(t, err, fault.RenameConflict)
	}

	// All files remain intact and unmodified.
	if data, err := os.ReadFile(filepath.Join(root, "old.txt")); err != nil || string(data) != "old" {
		t.Fatalf("old.txt changed: %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "existing.txt")); err != nil || string(data) != "keep-file" {
		t.Fatalf("existing.txt overwritten: %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "hardlink.txt")); err != nil || string(data) != "old" {
		t.Fatalf("hardlink.txt missing or changed: %q %v", data, err)
	}
}

func TestCaseOnlyRenameAndDistinctCaseHardLink(t *testing.T) {
	root := t.TempDir()
	driver := mustNewDriver(t, root)
	ctx := context.Background()

	// File case-only rename (matches test_api.py case-only scenario).
	source := filepath.Join(root, "album_ipad.TxT")
	if err := os.WriteFile(source, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	renamed, err := driver.Rename(ctx, "album_ipad.TxT", "Album_iPad.txt")
	if err != nil {
		t.Fatalf("case-only file rename failed: %v", err)
	}
	if renamed.Name != "Album_iPad.txt" || renamed.ID != "Album_iPad.txt" {
		t.Fatalf("unexpected case-only result: %+v", renamed)
	}
	items, err := driver.ListFiles(ctx, "")
	if err != nil || len(items) != 1 || items[0].Name != "Album_iPad.txt" {
		t.Fatalf("expected exact new case on disk, got %+v %v", items, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "Album_iPad.txt")); err != nil || string(data) != "content" {
		t.Fatalf("content lost during case-only rename: %q %v", data, err)
	}

	// Directory case-only rename.
	dir := filepath.Join(root, "myFolder")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inside.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirRenamed, err := driver.Rename(ctx, "myFolder", "MyFolder")
	if err != nil || !dirRenamed.IsDirectory || dirRenamed.Name != "MyFolder" {
		t.Fatalf("case-only dir rename failed: %+v %v", dirRenamed, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "MyFolder", "inside.txt")); err != nil || string(data) != "ok" {
		t.Fatalf("child lost during dir case-only rename: %q %v", data, err)
	}

	// Distinct case-variant hard link on case-sensitive filesystems must conflict.
	csDir := filepath.Join(root, "cs-hardlink")
	if err := os.Mkdir(csDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lower := filepath.Join(csDir, "report.txt")
	upper := filepath.Join(csDir, "REPORT.txt")
	if err := os.WriteFile(lower, []byte("shared"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(upper); err == nil {
		// Case-insensitive filesystem: verify hard link in another directory does NOT block case-only rename.
		otherLink := filepath.Join(root, "other-link.txt")
		if err := os.Link(lower, otherLink); err != nil {
			t.Fatal(err)
		}
		res, err := driver.Rename(ctx, "cs-hardlink/report.txt", "REPORT.txt")
		if err != nil || res.Name != "REPORT.txt" {
			t.Fatalf("case-only rename with cross-dir hard link should succeed: %+v %v", res, err)
		}
		return
	}
	if err := os.Link(lower, upper); err != nil {
		t.Fatal(err)
	}
	_, err = driver.Rename(ctx, "cs-hardlink/report.txt", "REPORT.txt")
	assertFaultCode(t, err, fault.RenameConflict)
	entries, err := driver.ListFiles(ctx, "cs-hardlink")
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected both hard link entries to remain, got %+v %v", entries, err)
	}
}

func TestSymlinksAreListedAsNonRenamableAndRejectedDirectly(t *testing.T) {
	for _, kind := range []string{"file", "directory", "missing"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			target := filepath.Join(root, "target")
			switch kind {
			case "file":
				if err := os.WriteFile(target, []byte("unchanged"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Mkdir(target, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(target, "child.txt"), []byte("unchanged"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			link := filepath.Join(root, "link")
			if err := os.Symlink(target, link); err != nil {
				if runtime.GOOS == "windows" {
					t.Skipf("symlink creation not permitted in this Windows environment: %v", err)
				}
				t.Fatal(err)
			}

			driver := mustNewDriver(t, root)
			ctx := context.Background()

			items, err := driver.ListFiles(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			var linkItem *storage.FileItem
			for i := range items {
				if items[i].Name == "link" {
					linkItem = &items[i]
					break
				}
			}
			if linkItem == nil {
				t.Fatalf("expected link in directory listing, got %+v", items)
			}
			if linkItem.IsDirectory || linkItem.CanRename == nil || *linkItem.CanRename {
				t.Fatalf("link item must have is_directory=false and can_rename=false: %+v", *linkItem)
			}

			for _, call := range []func() error{
				func() error { _, e := driver.GetMetadata(ctx, "link"); return e },
				func() error { _, e := driver.Rename(ctx, "link", "renamed"); return e },
				func() error { _, e := driver.ListFiles(ctx, "link"); return e },
			} {
				fe := assertFaultCode(t, call(), fault.Validation)
				if fe.Details["reason"] != "SYMBOLIC_LINK_UNSUPPORTED" {
					t.Fatalf("expected SYMBOLIC_LINK_UNSUPPORTED, got %#v", fe.Details)
				}
			}

			if kind == "directory" {
				for _, call := range []func() error{
					func() error { _, e := driver.GetMetadata(ctx, "link/child.txt"); return e },
					func() error { _, e := driver.Rename(ctx, "link/child.txt", "renamed.txt"); return e },
				} {
					fe := assertFaultCode(t, call(), fault.Validation)
					if fe.Details["reason"] != "SYMBOLIC_LINK_UNSUPPORTED" {
						t.Fatalf("expected SYMBOLIC_LINK_UNSUPPORTED under linked dir, got %#v", fe.Details)
					}
				}
			}
		})
	}
}

func TestRenameRejectsDanglingSymlinkTarget(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "source.txt"), []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	occupied := filepath.Join(root, "occupied.txt")
	if err := os.Symlink(filepath.Join(root, "missing.txt"), occupied); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation not permitted in this Windows environment: %v", err)
		}
		t.Fatal(err)
	}

	driver := mustNewDriver(t, root)
	_, err := driver.Rename(context.Background(), "source.txt", "occupied.txt")
	assertFaultCode(t, err, fault.RenameConflict)

	if data, err := os.ReadFile(filepath.Join(root, "source.txt")); err != nil || string(data) != "unchanged" {
		t.Fatalf("source.txt changed: %q %v", data, err)
	}
	if info, err := os.Lstat(occupied); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("dangling symlink target was modified: %v %v", info, err)
	}
}

func TestRenameManyProcessesEachItemIndependently(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt", "taken.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	driver := mustNewDriver(t, root)
	limits := driver.ExecutionLimits()
	if limits.BatchSize != 20 || limits.Concurrency != 1 {
		t.Fatalf("unexpected execution limits: %+v", limits)
	}

	outcomes := driver.RenameMany(context.Background(), []storage.RenameRequest{
		{FileID: "a.txt", NewName: "a-new.txt"},
		{FileID: "b.txt", NewName: "taken.txt"},
		{FileID: "missing.txt", NewName: "x.txt"},
	})
	if len(outcomes) != 3 {
		t.Fatalf("expected 3 outcomes, got %d", len(outcomes))
	}
	if outcomes["a.txt"].Err != nil || outcomes["a.txt"].File == nil || outcomes["a.txt"].File.ID != "a-new.txt" {
		t.Fatalf("expected a.txt to succeed, got %+v", outcomes["a.txt"])
	}
	assertFaultCode(t, outcomes["b.txt"].Err, fault.RenameConflict)
	assertFaultCode(t, outcomes["missing.txt"].Err, fault.NotFound)
}

type hookFSOps struct {
	base       fsOps
	listFn     func(rootPath string, relParts []string) ([]entryStat, error)
	statFn     func(rootPath string, relParts []string) (entryStat, error)
	renameFn   func(rootPath string, parentParts []string, oldName, newName string, validateName func(string) *storage.NameValidationIssue) (entryStat, bool, error)
}

func (h hookFSOps) listDir(rootPath string, relParts []string) ([]entryStat, error) {
	if h.listFn != nil {
		return h.listFn(rootPath, relParts)
	}
	return h.base.listDir(rootPath, relParts)
}

func (h hookFSOps) statEntry(rootPath string, relParts []string) (entryStat, error) {
	if h.statFn != nil {
		return h.statFn(rootPath, relParts)
	}
	return h.base.statEntry(rootPath, relParts)
}

func (h hookFSOps) renameEntry(
	rootPath string,
	parentParts []string,
	oldName, newName string,
	validateName func(string) *storage.NameValidationIssue,
) (entryStat, bool, error) {
	if h.renameFn != nil {
		return h.renameFn(rootPath, parentParts, oldName, newName, validateName)
	}
	return h.base.renameEntry(rootPath, parentParts, oldName, newName, validateName)
}

func TestRenameOSFailureClassifiedWithoutRetry(t *testing.T) {
	cases := []struct {
		name     string
		errno    int
		winerror *int
		wantCode fault.Code
		wantMsg  string
	}{
		{"ENOENT", posixENOENT, nil, fault.NotFound, ""},
		{"ENOTDIR", posixENOTDIR, nil, fault.NotFound, ""},
		{"EACCES", posixEACCES, nil, fault.PermissionDenied, ""},
		{"EPERM", posixEPERM, nil, fault.PermissionDenied, ""},
		{"EROFS", posixEROFS, nil, fault.PermissionDenied, ""},
		{"EEXIST", posixEEXIST, nil, fault.RenameConflict, ""},
		{"ENOTEMPTY", posixENOTEMPTY, nil, fault.RenameConflict, ""},
		{"EINVAL", posixEINVAL, nil, fault.Validation, ""},
		{"ENAMETOOLONG", posixENAMETOOLONG, nil, fault.Validation, ""},
		{"ENOSPC", posixENOSPC, nil, fault.Provider, ""},
		{"SHARING_VIOLATION", posixEACCES, intPtr(32), fault.Provider, "Local file is in use"},
		{"LOCK_VIOLATION", posixEACCES, intPtr(33), fault.Provider, "Local file is in use"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "old.txt"), []byte("data"), 0o600); err != nil {
				t.Fatal(err)
			}
			original := &syntheticOSError{errno: intPtr(tc.errno), winerror: tc.winerror, msg: "OS diagnostic"}
			calls := 0
			driver := mustNewDriver(t, root)
			driver.ops = hookFSOps{
				base: osFSOps{},
				renameFn: func(string, []string, string, string, func(string) *storage.NameValidationIssue) (entryStat, bool, error) {
					calls++
					return entryStat{}, false, original
				},
			}

			_, err := driver.Rename(context.Background(), "old.txt", "new.txt")
			fe := assertFaultCode(t, err, tc.wantCode)
			if !errors.Is(err, original) {
				t.Fatalf("expected cause to be preserved")
			}
			if fe.Details["errno"] != tc.errno || fe.Details["provider_type"] != "local" ||
				fe.Details["file_id"] != "old.txt" || fe.Details["new_name"] != "new.txt" {
				t.Fatalf("unexpected details: %#v", fe.Details)
			}
			if tc.winerror != nil && fe.Details["winerror"] != *tc.winerror {
				t.Fatalf("expected winerror %d, got %#v", *tc.winerror, fe.Details)
			}
			if tc.wantMsg != "" && fe.Message != tc.wantMsg {
				t.Fatalf("expected message %q, got %q", tc.wantMsg, fe.Message)
			}
			if calls != 1 {
				t.Fatalf("expected no retry (1 call), got %d", calls)
			}
		})
	}
}

func TestReadPermissionErrorNotReportedAsMissing(t *testing.T) {
	root := t.TempDir()
	denied := &syntheticOSError{errno: intPtr(posixEACCES), msg: "Access denied"}
	driver := mustNewDriver(t, root)
	driver.ops = hookFSOps{
		base: osFSOps{},
		listFn: func(string, []string) ([]entryStat, error) {
			return nil, denied
		},
		statFn: func(string, []string) (entryStat, error) {
			return entryStat{}, denied
		},
	}

	_, err := driver.ListFiles(context.Background(), "")
	fe := assertFaultCode(t, err, fault.PermissionDenied)
	if fe.Details["path"] != "" {
		t.Fatalf("expected path detail, got %#v", fe.Details)
	}

	_, err = driver.GetMetadata(context.Background(), "file.txt")
	fe = assertFaultCode(t, err, fault.PermissionDenied)
	if fe.Details["file_id"] != "file.txt" {
		t.Fatalf("expected file_id detail, got %#v", fe.Details)
	}
}

func TestConfirmationFailureAfterCommittedWriteReturnsOutcomeUnknown(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "old.txt"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	statErr := &syntheticOSError{errno: intPtr(posixEACCES), msg: "stat denied after rename"}
	driver := mustNewDriver(t, root)
	driver.ops = hookFSOps{
		base: osFSOps{},
		renameFn: func(rootPath string, parentParts []string, oldName, newName string, validateName func(string) *storage.NameValidationIssue) (entryStat, bool, error) {
			_, committed, err := (osFSOps{}).renameEntry(rootPath, parentParts, oldName, newName, validateName)
			if err != nil {
				return entryStat{}, committed, err
			}
			return entryStat{}, true, statErr
		},
	}

	_, err := driver.Rename(context.Background(), "old.txt", "new.txt")
	fe := assertFaultCode(t, err, fault.RenameOutcomeUnknown)
	if !errors.Is(err, statErr) || fe.Details["provider_type"] != "local" || fe.Details["errno"] != posixEACCES {
		t.Fatalf("unexpected RENAME_OUTCOME_UNKNOWN error: %+v", fe)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err != nil {
		t.Fatalf("expected committed rename target to exist: %v", err)
	}
}

func TestContextCancellationBeforeStart(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	driver := mustNewDriver(t, root)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := driver.ListFiles(ctx, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on ListFiles, got %v", err)
	}
	if _, err := driver.GetMetadata(ctx, "keep.txt"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on GetMetadata, got %v", err)
	}
	if _, err := driver.Rename(ctx, "keep.txt", "changed.txt"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on Rename, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "keep.txt")); err != nil {
		t.Fatalf("canceled rename modified file: %v", err)
	}
}

func TestListFilesReturnsCompleteSortedLargeDirectory(t *testing.T) {
	root := t.TempDir()
	const fileCount = 700
	pad := strings.Repeat("a", 80)

	for _, dirName := range []string{"zeta-dir", "Alpha-Dir"} {
		if err := os.Mkdir(filepath.Join(root, dirName), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wantNames := make([]string, fileCount)
	for i := range fileCount {
		prefix := "item"
		if i%2 == 0 {
			prefix = "ITEM"
		}
		index := fileCount - 1 - i
		name := fmt.Sprintf("%s-%04d-%s.txt", prefix, index, pad)
		wantNames[index] = name
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "Straße.txt"), []byte("de"), 0o600); err != nil {
		t.Fatal(err)
	}

	driver := mustNewDriver(t, root)
	items, err := driver.ListFiles(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	wantTotal := 2 + fileCount + 1
	if len(items) != wantTotal {
		t.Fatalf("expected %d items in directory listing, got %d", wantTotal, len(items))
	}
	if !items[0].IsDirectory || items[0].Name != "Alpha-Dir" || !items[1].IsDirectory || items[1].Name != "zeta-dir" {
		t.Fatalf("expected directories sorted first, got %+v %+v", items[0], items[1])
	}
	for i, wantName := range wantNames {
		if item := items[i+2]; item.IsDirectory || item.Name != wantName {
			t.Fatalf("expected file %q at sorted index %d, got %+v", wantName, i+2, item)
		}
	}
	last := items[len(items)-1]
	if last.Name != "Straße.txt" || last.Size == nil || *last.Size != 2 || last.ModifiedAt == nil {
		t.Fatalf("unexpected last sorted file: %+v", last)
	}
}
