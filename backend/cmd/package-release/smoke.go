package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func runSmokeCheck(binPath, distDir string, meta buildMetadata) error {
	verOut, err := exec.Command(binPath, "--version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("--version failed: %w (%s)", err, strings.TrimSpace(string(verOut)))
	}
	verLine := strings.TrimSpace(string(verOut))
	wantVer := fmt.Sprintf("Rename Studio %s (go=%s, built=%s)", meta.version, meta.goVersion, meta.builtAt)
	if verLine != wantVer {
		return fmt.Errorf("--version output = %q, want %q", verLine, wantVer)
	}

	probe, err := net.Listen("tcp4", "127.0.0.1:8000")
	if err != nil {
		return fmt.Errorf("port 127.0.0.1:8000 must be free before smoke check: %w", err)
	}
	_ = probe.Close()

	scratch, err := os.MkdirTemp("", "rename-studio-smoke-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(scratch) }()

	dataDir := filepath.Join(scratch, "data")
	localRoot := filepath.Join(scratch, "files")
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(localRoot, 0700); err != nil {
		return err
	}

	cmd := exec.Command(binPath, "--no-browser", "--debug", "--data-dir", dataDir)
	cmd.Env = append(os.Environ(),
		"LOCAL_STORAGE_ROOT="+localRoot,
		"STORAGE_STATE_FILE="+filepath.Join(dataDir, "settings.json"),
	)
	configureSmokeProcess(cmd)

	var stderr strings.Builder
	cmd.Stdout = io.Discard
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	stopChild := func() error {
		if err := interruptSmokeProcess(cmd.Process); err != nil {
			_ = cmd.Process.Kill()
			<-exited
			return err
		}
		select {
		case waitErr := <-exited:
			return waitErr
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			<-exited
			return errors.New("release binary did not stop within 15s")
		}
	}

	client := &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}

	instanceID, err := waitForSmokeHealth(client, exited)
	if err != nil {
		_ = stopChild()
		return fmt.Errorf("%w (stderr: %s)", err, stderr.String())
	}

	if err := checkSmokeEndpoints(client, distDir, instanceID, meta.version); err != nil {
		_ = stopChild()
		return err
	}

	if waitErr := stopChild(); waitErr != nil {
		return fmt.Errorf("release binary exited with error: %w (stderr: %s)", waitErr, stderr.String())
	}

	return verifySmokeLogs(filepath.Join(dataDir, ".runtime", "logs"))
}

func waitForSmokeHealth(client *http.Client, exited <-chan error) (string, error) {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			return "", fmt.Errorf("process exited before becoming ready: %v", err)
		default:
		}
		resp, err := client.Get("http://127.0.0.1:8000/api/health")
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && strings.TrimSpace(string(body)) == `{"status":"ok"}` {
				if id := resp.Header.Get("X-Rename-Studio-Instance"); id != "" {
					return id, nil
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", errors.New("service was not ready within 15 seconds")
}

func checkSmokeEndpoints(client *http.Client, distDir, instanceID, expectedVersion string) error {
	fetch := func(reqPath string) (int, http.Header, []byte, error) {
		resp, err := client.Get("http://127.0.0.1:8000" + reqPath)
		if err != nil {
			return 0, nil, nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, body, err
	}

	for _, p := range []string{"/health", "/api/health"} {
		code, hdr, body, err := fetch(p)
		if err != nil || code != http.StatusOK || strings.TrimSpace(string(body)) != `{"status":"ok"}` {
			return fmt.Errorf("%s check failed: code=%d err=%v", p, code, err)
		}
		if hdr.Get("X-Rename-Studio-Instance") != instanceID || hdr.Get("X-Rename-Studio-Version") != expectedVersion {
			return fmt.Errorf("%s headers mismatch: instance=%q version=%q", p, hdr.Get("X-Rename-Studio-Instance"), hdr.Get("X-Rename-Studio-Version"))
		}
	}

	indexBytes, err := os.ReadFile(filepath.Join(distDir, "index.html"))
	if err != nil {
		return err
	}
	for _, p := range []string{"/", "/index.html"} {
		code, hdr, body, err := fetch(p)
		if err != nil || code != http.StatusOK || !slices.Equal(body, indexBytes) || hdr.Get("Cache-Control") != "no-cache" {
			return fmt.Errorf("%s content or cache header mismatch (code=%d err=%v)", p, code, err)
		}
	}

	for _, apiPath := range []string{"/api/rules", "/api/storages", "/api/app-settings"} {
		code, _, body, err := fetch(apiPath)
		if err != nil || code != http.StatusOK || !json.Valid(body) {
			return fmt.Errorf("API %s invalid: code=%d err=%v", apiPath, code, err)
		}
	}

	code, _, body, err := fetch("/api/not-a-real-route")
	if err != nil || code != http.StatusNotFound || strings.TrimSpace(string(body)) != `{"detail":"Not Found"}` {
		return fmt.Errorf("expected 404 JSON on unknown route, got code=%d body=%q err=%v", code, body, err)
	}
	return nil
}

func verifySmokeLogs(logsRoot string) error {
	entries, err := os.ReadDir(logsRoot)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "session-") {
			continue
		}
		sessionDir := filepath.Join(logsRoot, entry.Name())
		if !isFile(filepath.Join(sessionDir, ".closed")) {
			return fmt.Errorf("missing .closed marker in %s", sessionDir)
		}
		raw, err := os.ReadFile(filepath.Join(sessionDir, "app.log"))
		if err != nil {
			return err
		}
		text := string(raw)
		if !strings.Contains(text, "Application started") || !strings.Contains(text, "Application stopped") {
			return fmt.Errorf("missing lifecycle entries in %s", sessionDir)
		}
		return nil
	}
	return errors.New("no session log directory created")
}
