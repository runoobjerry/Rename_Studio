package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/josephspurrier/goversioninfo"
)

const (
	windowsExecutableName = "Rename Studio.exe"
	windowsProductName    = "Rename Studio"
	windowsAppID          = "io.github.runoobjerry.renamestudio"
)

func parseWindowsFileVersion(version string) (goversioninfo.FileVersion, error) {
	trimmed := strings.TrimSpace(version)
	match := semverRe.FindStringSubmatch(trimmed)
	if match == nil {
		return goversioninfo.FileVersion{}, fmt.Errorf("invalid Windows version %q", version)
	}
	core, _, _ := strings.Cut(match[1], "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return goversioninfo.FileVersion{}, fmt.Errorf("invalid Windows version %q", version)
	}
	nums := make([]int, 3)
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > 65535 {
			return goversioninfo.FileVersion{}, fmt.Errorf("version component %q out of uint16 range in %q", part, version)
		}
		nums[i] = n
	}
	return goversioninfo.FileVersion{
		Major: nums[0],
		Minor: nums[1],
		Patch: nums[2],
		Build: 0,
	}, nil
}

func renderWindowsManifest(version string) (string, error) {
	fv, err := parseWindowsFileVersion(version)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity
    version="%s"
    processorArchitecture="*"
    name="%s"
    type="win32"
  />
  <description>%s</description>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security>
      <requestedPrivileges>
        <requestedExecutionLevel level="asInvoker" uiAccess="false" />
      </requestedPrivileges>
    </security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}" />
      <supportedOS Id="{1f676c76-80e1-4239-95bb-83d0f6d0da78}" />
    </application>
  </compatibility>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity
        type="win32"
        name="Microsoft.Windows.Common-Controls"
        version="6.0.0.0"
        processorArchitecture="*"
        publicKeyToken="6595b64144ccf1df"
        language="*"
      />
    </dependentAssembly>
  </dependency>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>
      <longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>
    </windowsSettings>
  </application>
</assembly>
`, fv.GetVersionString(), windowsAppID, windowsProductName), nil
}

func buildWindowsVersionInfo(version, iconPath, manifestPath string) (*goversioninfo.VersionInfo, error) {
	fv, err := parseWindowsFileVersion(version)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(iconPath) == "" {
		return nil, errors.New("Windows icon path must not be empty")
	}
	if strings.TrimSpace(manifestPath) == "" {
		return nil, errors.New("Windows manifest path must not be empty")
	}

	fileFlags := "00"
	if strings.Contains(version, "-") {
		// VS_FF_PRERELEASE
		fileFlags = "02"
	}

	vi := &goversioninfo.VersionInfo{
		FixedFileInfo: goversioninfo.FixedFileInfo{
			FileVersion:    fv,
			ProductVersion: fv,
			FileFlagsMask:  "3f",
			FileFlags:      fileFlags,
			FileOS:         "040004",
			FileType:       "01",
			FileSubType:    "00",
		},
		StringFileInfo: goversioninfo.StringFileInfo{
			FileDescription:  windowsProductName,
			FileVersion:      version,
			InternalName:     windowsProductName,
			OriginalFilename: windowsExecutableName,
			ProductName:      windowsProductName,
			ProductVersion:   version,
		},
		VarFileInfo: goversioninfo.VarFileInfo{
			Translation: goversioninfo.Translation{
				LangID:    goversioninfo.LngUSEnglish,
				CharsetID: goversioninfo.CsUnicode,
			},
		},
		IconPath:     iconPath,
		ManifestPath: manifestPath,
	}
	vi.Build()
	vi.Walk()
	return vi, nil
}

func stageWindowsResourceSyso(repoRoot, backendDir, goarch, version string) (func(), error) {
	iconPath := filepath.Join(repoRoot, "frontend", "src", "assets", "icons", "brand", "windows", "brand-mark.ico")
	if !isFile(iconPath) {
		return nil, fmt.Errorf("missing Windows icon asset: %s", iconPath)
	}

	manifest, err := renderWindowsManifest(version)
	if err != nil {
		return nil, fmt.Errorf("render Windows manifest: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "rename-studio-winres-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	manifestPath := filepath.Join(tmpDir, "rename-studio.manifest")
	if err := os.WriteFile(manifestPath, []byte(manifest), 0644); err != nil {
		return nil, fmt.Errorf("write temporary Windows manifest: %w", err)
	}

	vi, err := buildWindowsVersionInfo(version, iconPath, manifestPath)
	if err != nil {
		return nil, fmt.Errorf("build Windows version info: %w", err)
	}

	sysoPath := filepath.Join(backendDir, "cmd", "rename-studio", fmt.Sprintf("rsrc_windows_%s.syso", goarch))
	_ = os.Remove(sysoPath)
	if err := vi.WriteSyso(sysoPath, goarch); err != nil {
		_ = os.Remove(sysoPath)
		return nil, fmt.Errorf("write Windows resource syso: %w", err)
	}
	return func() { _ = os.Remove(sysoPath) }, nil
}
