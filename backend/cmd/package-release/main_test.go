package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/josephspurrier/goversioninfo"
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

func TestTargetBinaryName(t *testing.T) {
	if got := (targetSpec{goos: "windows", goarch: "amd64"}).binaryName(); got != "Rename Studio.exe" {
		t.Fatalf("windows binaryName = %q, want %q", got, "Rename Studio.exe")
	}
	if got := (targetSpec{goos: "darwin", goarch: "arm64"}).binaryName(); got != "rename-studio" {
		t.Fatalf("darwin binaryName = %q, want %q", got, "rename-studio")
	}
	if got := (targetSpec{goos: "linux", goarch: "amd64"}).binaryName(); got != "rename-studio" {
		t.Fatalf("linux binaryName = %q, want %q", got, "rename-studio")
	}
}

func TestParseWindowsFileVersion(t *testing.T) {
	got, err := parseWindowsFileVersion("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	want := goversioninfo.FileVersion{Major: 1, Minor: 2, Patch: 3, Build: 0}
	if got != want {
		t.Fatalf("release FileVersion = %+v, want %+v", got, want)
	}

	got, err = parseWindowsFileVersion("1.0.0-alpha4")
	if err != nil {
		t.Fatal(err)
	}
	want = goversioninfo.FileVersion{Major: 1, Minor: 0, Patch: 0, Build: 0}
	if got != want {
		t.Fatalf("prerelease FileVersion = %+v, want %+v", got, want)
	}

	for _, invalid := range []string{"", "not-a-version", "70000.0.0"} {
		if _, err := parseWindowsFileVersion(invalid); err == nil {
			t.Fatalf("expected error for invalid version %q", invalid)
		}
	}
}

func TestRenderWindowsManifest(t *testing.T) {
	manifest, err := renderWindowsManifest("1.0.0-alpha4")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`version="1.0.0.0"`,
		`name="io.github.runoobjerry.renamestudio"`,
		`<requestedExecutionLevel level="asInvoker" uiAccess="false" />`,
		`name="Microsoft.Windows.Common-Controls"`,
		`<dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>`,
		`<longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>`,
	} {
		if !strings.Contains(manifest, want) {
			t.Fatalf("Windows manifest missing expected fragment:\n%s\n\ngot:\n%s", want, manifest)
		}
	}
}

func TestBuildWindowsVersionInfoAndWriteSyso(t *testing.T) {
	iconPath := filepath.Join("..", "..", "..", "frontend", "src", "assets", "icons", "brand", "windows", "brand-mark.ico")
	iconInfo, err := os.Stat(iconPath)
	if err != nil {
		t.Fatalf("missing Windows icon fixture: %v", err)
	}

	manifest, err := renderWindowsManifest("1.0.0-alpha4")
	if err != nil {
		t.Fatal(err)
	}
	tmpDir := t.TempDir()
	manifestPath := filepath.Join(tmpDir, "rename-studio.manifest")
	if err := os.WriteFile(manifestPath, []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}

	vi, err := buildWindowsVersionInfo("1.0.0-alpha4", iconPath, manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if vi.StringFileInfo.OriginalFilename != "Rename Studio.exe" || vi.StringFileInfo.ProductName != "Rename Studio" {
		t.Fatalf("unexpected StringFileInfo: %+v", vi.StringFileInfo)
	}
	if vi.FixedFileInfo.FileFlags != "02" {
		t.Fatalf("prerelease FileFlags = %q, want 02", vi.FixedFileInfo.FileFlags)
	}

	sysoPath := filepath.Join(tmpDir, "rsrc_windows_amd64.syso")
	if err := vi.WriteSyso(sysoPath, "amd64"); err != nil {
		t.Fatal(err)
	}
	sysoInfo, err := os.Stat(sysoPath)
	if err != nil {
		t.Fatal(err)
	}
	if sysoInfo.Size() <= iconInfo.Size() {
		t.Fatalf("expected syso (%d bytes) to embed icon (%d bytes) plus version info and manifest", sysoInfo.Size(), iconInfo.Size())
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
