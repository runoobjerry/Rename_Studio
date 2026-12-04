package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/webui"
)

type targetSpec struct {
	goos   string
	goarch string
}

func (t targetSpec) isMacOS() bool {
	return t.goos == "darwin"
}

func (t targetSpec) binaryName() string {
	if t.goos == "windows" {
		return windowsExecutableName
	}
	return "rename-studio"
}

func (t targetSpec) archiveName(version string) string {
	ext := "zip"
	if t.isMacOS() {
		ext = "dmg"
	}
	return fmt.Sprintf("Rename_Studio-v%s-%s-%s.%s", version, t.goos, t.goarch, ext)
}

const appPkgPath = "github.com/runoobjerry/Rename_Studio_Go/backend/internal/app"

var (
	semverRe              = regexp.MustCompile(`^v?((?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-(?:alpha|beta|rc)(?:0|[1-9][0-9]*))?)$`)
	minZipModTime         = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
	defaultArchiveModTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
)

type buildMetadata struct {
	version        string
	builtAt        string
	goVersion      string
	archiveModTime time.Time
}

type checksumEntry struct {
	name   string
	digest string
}

func main() {
	platformFlag := flag.String("platform", "host", "target platform: host, windows, macos, linux, or all")
	versionFlag := flag.String("version", "", "release version (defaults to frontend/package.json)")
	outDirFlag := flag.String("output", "", "release output directory (defaults to <repo>/dist)")
	skipFrontend := flag.Bool("skip-frontend", false, "reuse existing frontend/dist without running npm run build")
	binaryOnly := flag.Bool("binary-only", false, "build only the standalone executable(s) without creating release archives")
	smokeCheck := flag.Bool("smoke-check", false, "run an isolated smoke test against the host release binary")
	overwrite := flag.Bool("overwrite", false, "overwrite existing release binary or archive files")
	flag.Parse()

	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}

	if err := run(*platformFlag, *versionFlag, *outDirFlag, *skipFrontend, *binaryOnly, *smokeCheck, *overwrite); err != nil {
		fmt.Fprintln(os.Stderr, "package-release:", err)
		os.Exit(1)
	}
}

func run(platform, rawVersion, rawOutDir string, skipFrontend, binaryOnly, smokeCheck, overwrite bool) error {
	repoRoot, err := findRepoRoot()
	if err != nil {
		return err
	}

	version, err := resolveVersion(repoRoot, rawVersion)
	if err != nil {
		return err
	}

	targets, err := resolveTargets(platform)
	if err != nil {
		return err
	}

	builtAt, archiveModTime, err := resolveBuildTimes()
	if err != nil {
		return err
	}

	outRoot := rawOutDir
	if outRoot == "" {
		outRoot = filepath.Join(repoRoot, "dist")
	}
	outRoot, err = filepath.Abs(outRoot)
	if err != nil {
		return err
	}

	frontendDir := filepath.Join(repoRoot, "frontend")
	if !skipFrontend {
		if err := buildFrontend(frontendDir); err != nil {
			return err
		}
	}

	distDir := filepath.Join(frontendDir, "dist")
	if err := webui.ValidateBuild(os.DirFS(distDir)); err != nil {
		return fmt.Errorf("validate frontend/dist: %w", err)
	}

	backendDir := filepath.Join(repoRoot, "backend")
	meta := buildMetadata{
		version:        version,
		builtAt:        builtAt,
		goVersion:      runtime.Version(),
		archiveModTime: archiveModTime,
	}

	stagedDist := filepath.Join(backendDir, "internal", "webui", "dist")
	if err := stageDir(distDir, stagedDist); err != nil {
		return fmt.Errorf("stage embedded WebUI assets: %w", err)
	}
	defer func() { _ = os.RemoveAll(stagedDist) }()

	releaseDir := filepath.Join(outRoot, "releases")
	multi := len(targets) > 1
	var hostBinary string
	var checksums []checksumEntry
	for _, target := range targets {
		binSubdir := filepath.Join(outRoot, "bin")
		if multi {
			binSubdir = filepath.Join(binSubdir, target.goos+"-"+target.goarch)
		}
		binPath := filepath.Join(binSubdir, target.binaryName())
		if err := buildReleaseBinary(repoRoot, backendDir, target, meta, binPath, overwrite); err != nil {
			return err
		}
		fmt.Printf("Built binary: %s\n", binPath)

		if target.goos == runtime.GOOS && target.goarch == runtime.GOARCH {
			hostBinary = binPath
		}

		if !binaryOnly {
			var (
				archivePath string
				sumPath     string
				digest      string
				err         error
			)
			if target.isMacOS() {
				var appDir string
				appDir, archivePath, sumPath, digest, err = packageMacOSDMG(repoRoot, target, version, binPath, outRoot, releaseDir, overwrite)
				if err == nil && target.goos == runtime.GOOS && target.goarch == runtime.GOARCH {
					hostBinary = filepath.Join(appDir, "Contents", "MacOS", target.binaryName())
				}
			} else {
				archivePath, sumPath, digest, err = packageZip(repoRoot, target, version, binPath, releaseDir, meta.archiveModTime, overwrite)
			}
			if err != nil {
				return err
			}
			checksums = append(checksums, checksumEntry{
				name:   filepath.Base(archivePath),
				digest: digest,
			})
			fmt.Printf("Created archive: %s\nChecksum: %s\n", archivePath, sumPath)
		}
	}

	if !binaryOnly && len(checksums) > 0 {
		checksumsPath, err := writeChecksumsFile(releaseDir, checksums, overwrite)
		if err != nil {
			return err
		}
		fmt.Printf("Checksums: %s\n", checksumsPath)
	}

	if smokeCheck {
		if hostBinary == "" {
			return fmt.Errorf("--smoke-check requires a target matching host %s/%s", runtime.GOOS, runtime.GOARCH)
		}
		if err := runSmokeCheck(hostBinary, distDir, meta); err != nil {
			return fmt.Errorf("smoke check failed: %w", err)
		}
		fmt.Println("Smoke check passed: version metadata, WebUI, APIs, instance headers, logs, and graceful shutdown verified.")
	}
	return nil
}

func findRepoRoot() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for _, candidate := range []string{cwd, filepath.Dir(cwd)} {
		if isFile(filepath.Join(candidate, "backend", "go.mod")) && isFile(filepath.Join(candidate, "frontend", "package.json")) {
			return candidate, nil
		}
	}
	return "", errors.New("run from the repository root or backend/ directory")
}

func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func resolveVersion(repoRoot, raw string) (string, error) {
	if raw == "" {
		data, err := os.ReadFile(filepath.Join(repoRoot, "frontend", "package.json"))
		if err != nil {
			return "", fmt.Errorf("read frontend/package.json: %w", err)
		}
		var pkg struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(data, &pkg); err != nil {
			return "", fmt.Errorf("parse frontend/package.json: %w", err)
		}
		raw = pkg.Version
	}
	m := semverRe.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return "", fmt.Errorf("invalid version %q (expected X.Y.Z or X.Y.Z-alphaN/betaN/rcN)", raw)
	}
	return m[1], nil
}

func resolveTargets(platform string) ([]targetSpec, error) {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "", "host":
		return []targetSpec{{goos: runtime.GOOS, goarch: runtime.GOARCH}}, nil
	case "windows":
		return []targetSpec{{goos: "windows", goarch: "amd64"}}, nil
	case "macos", "darwin":
		return []targetSpec{{goos: "darwin", goarch: "arm64"}}, nil
	case "linux":
		return []targetSpec{{goos: "linux", goarch: "amd64"}}, nil
	case "all":
		return []targetSpec{
			{goos: "windows", goarch: "amd64"},
			{goos: "darwin", goarch: "arm64"},
		}, nil
	default:
		return nil, fmt.Errorf("unsupported platform %q (use host, windows, macos, linux, or all)", platform)
	}
}

func buildFrontend(frontendDir string) error {
	npm := "npm"
	if runtime.GOOS == "windows" {
		npm = "npm.cmd"
	}
	cmd := exec.Command(npm, "run", "build")
	cmd.Dir = frontendDir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("frontend build failed (run npm ci in frontend/ first if needed): %w", err)
	}
	return nil
}

func stageDir(srcDir, dstDir string) error {
	if err := os.RemoveAll(dstDir); err != nil {
		return err
	}
	return filepath.WalkDir(srcDir, func(current string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, current)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dstDir, 0755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("unexpected symlink in frontend/dist: %s", rel)
		}
		if isForbiddenPackageEntry(filepath.ToSlash(rel)) {
			return fmt.Errorf("unexpected local file in frontend/dist: %s", rel)
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		return copyRegularFile(current, target, 0644)
	})
}

func isForbiddenPackageEntry(relSlash string) bool {
	for _, part := range strings.Split(relSlash, "/") {
		if strings.HasPrefix(part, ".env") || strings.HasPrefix(part, "settings.json") {
			return true
		}
		switch part {
		case ".runtime", "node_modules", ".DS_Store":
			return true
		}
		if strings.HasSuffix(part, ".log") {
			return true
		}
	}
	return false
}

func copyRegularFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func resolveBuildTimes() (string, time.Time, error) {
	if raw := strings.TrimSpace(os.Getenv("SOURCE_DATE_EPOCH")); raw != "" {
		sec, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return "", time.Time{}, fmt.Errorf("invalid SOURCE_DATE_EPOCH %q: %w", raw, err)
		}
		ts := time.Unix(sec, 0).UTC()
		if ts.Before(minZipModTime) {
			return "", time.Time{}, fmt.Errorf("SOURCE_DATE_EPOCH %q must be on or after %s", raw, minZipModTime.Format(time.RFC3339))
		}
		return ts.Format(time.RFC3339), ts, nil
	}
	return time.Now().UTC().Format(time.RFC3339), defaultArchiveModTime, nil
}

func buildReleaseBinary(repoRoot, backendDir string, target targetSpec, meta buildMetadata, outPath string, overwrite bool) error {
	if !overwrite {
		if _, err := os.Stat(outPath); err == nil {
			return fmt.Errorf("binary already exists: %s (pass --overwrite to replace)", outPath)
		}
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
		return err
	}
	if target.goos == "windows" {
		cleanupSyso, err := stageWindowsResourceSyso(repoRoot, backendDir, target.goarch, meta.version)
		if err != nil {
			return err
		}
		defer cleanupSyso()
	}
	ldflags := fmt.Sprintf(
		"-s -w -X %s.Version=%s -X %s.BuiltAt=%s -X %s.GoVersion=%s",
		appPkgPath, meta.version,
		appPkgPath, meta.builtAt,
		appPkgPath, meta.goVersion,
	)
	if target.goos == "windows" {
		ldflags = "-H=windowsgui " + ldflags
	}
	cmd := exec.Command("go", "build", "-tags", "release", "-trimpath", "-ldflags", ldflags, "-o", outPath, "./cmd/rename-studio")
	cmd.Dir = backendDir
	cmd.Env = append(os.Environ(),
		"CGO_ENABLED=0",
		"GOOS="+target.goos,
		"GOARCH="+target.goarch,
	)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

type zipEntry struct {
	name string
	src  string
	mode fs.FileMode
}

func packageZip(repoRoot string, target targetSpec, version, binPath, releaseDir string, modTime time.Time, overwrite bool) (string, string, string, error) {
	if err := os.MkdirAll(releaseDir, 0755); err != nil {
		return "", "", "", err
	}
	archivePath := filepath.Join(releaseDir, target.archiveName(version))
	sumPath := archivePath + ".sha256"
	if !overwrite {
		for _, p := range []string{archivePath, sumPath} {
			if _, err := os.Stat(p); err == nil {
				return "", "", "", fmt.Errorf("release output already exists: %s (pass --overwrite to replace)", filepath.Base(p))
			}
		}
	}

	binMode := fs.FileMode(0644)
	if target.goos != "windows" {
		binMode = 0755
	}
	entries := []zipEntry{
		{name: "Rename_Studio/" + target.binaryName(), src: binPath, mode: binMode},
		{name: "Rename_Studio/LICENSE", src: filepath.Join(repoRoot, "LICENSE"), mode: 0644},
		{name: "Rename_Studio/README.md", src: filepath.Join(repoRoot, "README.md"), mode: 0644},
	}
	slices.SortFunc(entries, func(a, b zipEntry) int {
		return strings.Compare(a.name, b.name)
	})

	tmpArchive := archivePath + ".tmp"
	_ = os.Remove(tmpArchive)
	if err := writeZip(tmpArchive, entries, modTime); err != nil {
		_ = os.Remove(tmpArchive)
		return "", "", "", err
	}
	if err := os.Rename(tmpArchive, archivePath); err != nil {
		_ = os.Remove(tmpArchive)
		return "", "", "", err
	}

	digest, err := sha256File(archivePath)
	if err != nil {
		return "", "", "", err
	}
	sumLine := fmt.Sprintf("%s  %s\n", digest, filepath.Base(archivePath))
	if err := os.WriteFile(sumPath, []byte(sumLine), 0644); err != nil {
		return "", "", "", err
	}
	return archivePath, sumPath, digest, nil
}

func writeChecksumsFile(releaseDir string, entries []checksumEntry, overwrite bool) (string, error) {
	if err := os.MkdirAll(releaseDir, 0755); err != nil {
		return "", err
	}
	checksumsPath := filepath.Join(releaseDir, "checksums.txt")
	if !overwrite {
		if _, err := os.Stat(checksumsPath); err == nil {
			return "", fmt.Errorf("release output already exists: checksums.txt (pass --overwrite to replace)")
		}
	}
	slices.SortFunc(entries, func(a, b checksumEntry) int {
		return strings.Compare(a.name, b.name)
	})
	var b strings.Builder
	for _, entry := range entries {
		fmt.Fprintf(&b, "%s  %s\n", entry.digest, entry.name)
	}
	tmpPath := checksumsPath + ".tmp"
	_ = os.Remove(tmpPath)
	if err := os.WriteFile(tmpPath, []byte(b.String()), 0644); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, checksumsPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return checksumsPath, nil
}

func writeZip(dst string, entries []zipEntry, modTime time.Time) (err error) {
	if modTime.IsZero() {
		modTime = defaultArchiveModTime
	}
	fixedModTime := modTime.UTC()

	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	defer func() {
		err = errors.Join(err, zw.Close(), f.Close())
	}()

	for _, entry := range entries {
		info, err := os.Stat(entry.src)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("package input must be regular file: %s", entry.src)
		}
		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		hdr.Name = entry.name
		hdr.Method = zip.Deflate
		hdr.Modified = fixedModTime
		hdr.ModifiedTime = 0
		hdr.ModifiedDate = 0
		hdr.SetMode(entry.mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		in, err := os.Open(entry.src)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(w, in)
		_ = in.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}

func sha256File(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
