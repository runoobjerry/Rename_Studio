package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStageDirRejectsForbiddenFiles(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "staged")
	if err := os.WriteFile(filepath.Join(src, "index.html"), []byte("<html></html>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, ".env"), []byte("SECRET=1"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := stageDir(src, dst); err == nil {
		t.Fatal("expected forbidden .env file to fail staging")
	}
}

func TestPackageZipPermissionsAndDeterminism(t *testing.T) {
	repo := t.TempDir()
	for _, f := range []string{"LICENSE", "README.md"} {
		if err := os.WriteFile(filepath.Join(repo, f), []byte(f), 0644); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(t.TempDir(), "rename-studio")
	if err := os.WriteFile(bin, []byte("binary"), 0755); err != nil {
		t.Fatal(err)
	}

	target := targetSpec{goos: "linux", goarch: "amd64"}
	archive, _, digest1, err := packageZip(repo, target, "1.0.0-alpha4", bin, filepath.Join(t.TempDir(), "r1"), defaultArchiveModTime, false)
	if err != nil {
		t.Fatal(err)
	}

	r, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()

	for _, f := range r.File {
		if !f.Modified.Equal(defaultArchiveModTime) {
			t.Fatalf("ZIP entry %s Modified = %v, want %v", f.Name, f.Modified, defaultArchiveModTime)
		}
		if f.Name == "Rename_Studio/rename-studio" && f.Mode()&0111 == 0 {
			t.Fatalf("expected executable permission in ZIP header, got %v", f.Mode())
		}
	}

	later := time.Date(2025, 6, 15, 10, 20, 30, 0, time.UTC)
	for _, p := range []string{filepath.Join(repo, "LICENSE"), filepath.Join(repo, "README.md"), bin} {
		if err := os.Chtimes(p, later, later); err != nil {
			t.Fatal(err)
		}
	}

	_, _, digest2, err := packageZip(repo, target, "1.0.0-alpha4", bin, filepath.Join(t.TempDir(), "r2"), defaultArchiveModTime, false)
	if err != nil {
		t.Fatal(err)
	}
	if digest1 != digest2 {
		t.Fatalf("expected identical ZIP digest despite source mtime changes: %s != %s", digest1, digest2)
	}
}

func TestTargetArchiveName(t *testing.T) {
	if got := (targetSpec{goos: "windows", goarch: "amd64"}).archiveName("1.0.0"); got != "Rename_Studio-v1.0.0-windows-amd64.zip" {
		t.Fatalf("windows archiveName = %q", got)
	}
	if got := (targetSpec{goos: "darwin", goarch: "arm64"}).archiveName("1.0.0-alpha4"); got != "Rename_Studio-v1.0.0-alpha4-darwin-arm64.dmg" {
		t.Fatalf("macos archiveName = %q", got)
	}
}

func TestSplitMacOSBundleVersion(t *testing.T) {
	short, bundle := splitMacOSBundleVersion("1.2.3")
	if short != "1.2.3" || bundle != "1.2.3" {
		t.Fatalf("release split = (%q, %q), want (1.2.3, 1.2.3)", short, bundle)
	}
	short, bundle = splitMacOSBundleVersion("1.2.3-alpha4")
	if short != "1.2.3" || bundle != "1.2.3-alpha4" {
		t.Fatalf("prerelease split = (%q, %q), want (1.2.3, 1.2.3-alpha4)", short, bundle)
	}
}

func TestRenderMacOSInfoPlist(t *testing.T) {
	plist, err := renderMacOSInfoPlist("1.0.0-alpha4")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<key>CFBundleExecutable</key>\n\t<string>RenameStudio</string>",
		"<key>CFBundleIconFile</key>\n\t<string>AppIcon</string>",
		"<key>CFBundleIdentifier</key>\n\t<string>io.github.runoobjerry.renamestudio</string>",
		"<key>CFBundleShortVersionString</key>\n\t<string>1.0.0</string>",
		"<key>CFBundleVersion</key>\n\t<string>1.0.0-alpha4</string>",
		"<key>LSMinimumSystemVersion</key>\n\t<string>12.0</string>",
		"<key>LSUIElement</key>\n\t<true/>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("Info.plist missing expected fragment:\n%s\n\ngot:\n%s", want, plist)
		}
	}
}
