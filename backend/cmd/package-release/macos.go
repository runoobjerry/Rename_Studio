package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	macOSAppName          = "Rename Studio.app"
	macOSLauncherName     = "RenameStudio"
	macOSBundleID         = "io.github.runoobjerry.renamestudio"
	macOSMinSystemVersion = "12.0"
)

func splitMacOSBundleVersion(version string) (shortVersion, bundleVersion string) {
	trimmed := strings.TrimSpace(version)
	short, _, _ := strings.Cut(trimmed, "-")
	return short, trimmed
}

func swiftTargetTriple(goarch string) (string, error) {
	switch goarch {
	case "arm64":
		return "arm64-apple-macos" + macOSMinSystemVersion, nil
	case "amd64":
		return "x86_64-apple-macos" + macOSMinSystemVersion, nil
	default:
		return "", fmt.Errorf("unsupported macOS architecture %q", goarch)
	}
}

func renderMacOSInfoPlist(version string) (string, error) {
	shortVersion, bundleVersion := splitMacOSBundleVersion(version)
	if shortVersion == "" || bundleVersion == "" {
		return "", errors.New("macOS bundle version must not be empty")
	}
	escShort, err := escapeXMLText(shortVersion)
	if err != nil {
		return "", err
	}
	escBundle, err := escapeXMLText(bundleVersion)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>en</string>
	<key>CFBundleDisplayName</key>
	<string>Rename Studio</string>
	<key>CFBundleExecutable</key>
	<string>%s</string>
	<key>CFBundleIconFile</key>
	<string>AppIcon</string>
	<key>CFBundleIdentifier</key>
	<string>%s</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>Rename Studio</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>%s</string>
	<key>CFBundleVersion</key>
	<string>%s</string>
	<key>LSMinimumSystemVersion</key>
	<string>%s</string>
	<key>LSUIElement</key>
	<true/>
	<key>NSHighResolutionCapable</key>
	<true/>
</dict>
</plist>
`, macOSLauncherName, macOSBundleID, escShort, escBundle, macOSMinSystemVersion), nil
}

func escapeXMLText(s string) (string, error) {
	var buf bytes.Buffer
	if err := xml.EscapeText(&buf, []byte(s)); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func packageMacOSDMG(repoRoot string, target targetSpec, version, binPath, outRoot, releaseDir string, overwrite bool) (string, string, string, string, error) {
	if runtime.GOOS != "darwin" {
		return "", "", "", "", errors.New("macOS .app/.dmg packaging must run on macOS (use --binary-only to compile the Go binary on other platforms)")
	}
	if err := os.MkdirAll(releaseDir, 0755); err != nil {
		return "", "", "", "", err
	}

	dmgPath := filepath.Join(releaseDir, target.archiveName(version))
	sumPath := dmgPath + ".sha256"
	if !overwrite {
		for _, p := range []string{dmgPath, sumPath} {
			if _, err := os.Stat(p); err == nil {
				return "", "", "", "", fmt.Errorf("release output already exists: %s (pass --overwrite to replace)", filepath.Base(p))
			}
		}
	}

	appDir := filepath.Join(outRoot, "app", macOSAppName)
	if err := buildMacOSAppBundle(repoRoot, target, version, binPath, appDir); err != nil {
		return "", "", "", "", err
	}

	if err := createMacOSDMG(appDir, dmgPath); err != nil {
		return "", "", "", "", err
	}

	digest, err := sha256File(dmgPath)
	if err != nil {
		return "", "", "", "", err
	}
	sumLine := fmt.Sprintf("%s  %s\n", digest, filepath.Base(dmgPath))
	if err := os.WriteFile(sumPath, []byte(sumLine), 0644); err != nil {
		return "", "", "", "", err
	}
	return appDir, dmgPath, sumPath, digest, nil
}

func buildMacOSAppBundle(repoRoot string, target targetSpec, version, binPath, appDir string) error {
	triple, err := swiftTargetTriple(target.goarch)
	if err != nil {
		return err
	}

	if err := os.RemoveAll(appDir); err != nil {
		return err
	}
	contentsDir := filepath.Join(appDir, "Contents")
	macOSDir := filepath.Join(contentsDir, "MacOS")
	resourcesDir := filepath.Join(contentsDir, "Resources")
	for _, dir := range []string{macOSDir, resourcesDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}

	swiftSrc := filepath.Join(repoRoot, "packaging", "macos", "main.swift")
	launcherPath := filepath.Join(macOSDir, macOSLauncherName)
	if err := runTool("swiftc", "-O", "-target", triple, "-o", launcherPath, swiftSrc); err != nil {
		return fmt.Errorf("compile macOS Swift host: %w", err)
	}

	bundledBackend := filepath.Join(macOSDir, target.binaryName())
	if err := copyRegularFile(binPath, bundledBackend, 0755); err != nil {
		return fmt.Errorf("copy backend binary into app bundle: %w", err)
	}

	plistContent, err := renderMacOSInfoPlist(version)
	if err != nil {
		return err
	}
	plistPath := filepath.Join(contentsDir, "Info.plist")
	if err := os.WriteFile(plistPath, []byte(plistContent), 0644); err != nil {
		return err
	}
	if err := runTool("plutil", "-lint", plistPath); err != nil {
		return fmt.Errorf("validate Info.plist: %w", err)
	}

	iconsDir := filepath.Join(repoRoot, "frontend", "src", "assets", "icons", "brand", "macos")
	resourceCopies := [][2]string{
		{filepath.Join(iconsDir, "brand-mark.icns"), filepath.Join(resourcesDir, "AppIcon.icns")},
		{filepath.Join(iconsDir, "menubarTemplate.png"), filepath.Join(resourcesDir, "menubarTemplate.png")},
		{filepath.Join(iconsDir, "menubarTemplate@2x.png"), filepath.Join(resourcesDir, "menubarTemplate@2x.png")},
		{filepath.Join(repoRoot, "LICENSE"), filepath.Join(resourcesDir, "LICENSE")},
	}
	for _, pair := range resourceCopies {
		if err := copyRegularFile(pair[0], pair[1], 0644); err != nil {
			return fmt.Errorf("copy macOS resource %s: %w", filepath.Base(pair[1]), err)
		}
	}

	identity := strings.TrimSpace(os.Getenv("MACOS_CODESIGN_IDENTITY"))
	if identity == "" {
		identity = "-"
	}
	// Sign inner executable before signing the outer .app bundle.
	if err := runTool("codesign", "--force", "--sign", identity, bundledBackend); err != nil {
		return fmt.Errorf("sign bundled backend binary: %w", err)
	}
	if err := runTool("codesign", "--force", "--sign", identity, appDir); err != nil {
		return fmt.Errorf("sign macOS app bundle: %w", err)
	}
	if err := runTool("codesign", "--verify", "--deep", "--strict", appDir); err != nil {
		return fmt.Errorf("verify macOS app signature: %w", err)
	}
	return nil
}

func createMacOSDMG(appDir, dmgPath string) error {
	stagingDir, err := os.MkdirTemp("", "rename-studio-dmg-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stagingDir) }()

	stagedApp := filepath.Join(stagingDir, macOSAppName)
	if err := runTool("cp", "-R", appDir, stagedApp); err != nil {
		return fmt.Errorf("stage app bundle for DMG: %w", err)
	}
	if err := os.Symlink("/Applications", filepath.Join(stagingDir, "Applications")); err != nil {
		return fmt.Errorf("create Applications symlink in DMG staging: %w", err)
	}

	tmpDMG := dmgPath + ".tmp.dmg"
	_ = os.Remove(tmpDMG)
	if err := runTool(
		"hdiutil", "create",
		"-volname", "Rename Studio",
		"-srcfolder", stagingDir,
		"-ov",
		"-format", "UDZO",
		"-imagekey", "zlib-level=9",
		tmpDMG,
	); err != nil {
		_ = os.Remove(tmpDMG)
		return fmt.Errorf("create macOS DMG: %w", err)
	}
	if err := os.Rename(tmpDMG, dmgPath); err != nil {
		_ = os.Remove(tmpDMG)
		return err
	}
	return nil
}

func runTool(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
