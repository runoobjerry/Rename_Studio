package app

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestShutdownDrainsStartedRequest(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, release, shuttingDown := make(chan struct{}), make(chan struct{}), make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
			io.WriteString(w, "finished")
		case <-r.Context().Done():
			return
		}
	})}
	server.RegisterOnShutdown(func() { close(shuttingDown) })
	done := make(chan error, 1)
	go func() { done <- serveWithReady(ctx, server, listener, nil, nil) }()
	result := make(chan string, 1)
	go func() {
		client := http.Client{Timeout: 5 * time.Second}
		resp, err := client.Get("http://" + listener.Addr().String())
		if err != nil {
			result <- err.Error()
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			result <- err.Error()
			return
		}
		result <- string(body)
	}()
	select {
	case <-started:
	case message := <-result:
		t.Fatalf("request did not start: %s", message)
	case <-time.After(5 * time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	select {
	case <-shuttingDown:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not start")
	}
	close(release)
	if got := <-result; got != "finished" {
		t.Fatalf("in-flight request: %s", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRunStandaloneAndReuseInstance(t *testing.T) {
	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()

	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	localRoot := filepath.Join(tmp, "files")
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(localRoot, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCAL_STORAGE_ROOT", localRoot)
	t.Setenv("STORAGE_STATE_FILE", filepath.Join(dataDir, "settings.json"))
	t.Setenv("FRONTEND_ORIGIN", "http://localhost:5173")

	static := fstest.MapFS{
		"index.html":     {Data: []byte(`<!doctype html><html><script src="/assets/main.js"></script></html>`)},
		"assets/main.js": {Data: []byte(`console.log("hi");`)},
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var out1, errOut1 bytes.Buffer
	opened := make(chan string, 2)
	ready := make(chan string, 1)
	done1 := make(chan error, 1)

	go func() {
		done1 <- RunWithOptions(ctx, Options{
			DataDir:     dataDir,
			RuntimeDir:  filepath.Join(dataDir, ".runtime"),
			LogLevel:    "INFO",
			ListenAddr:  addr,
			StaticFS:    static,
			Standalone:  true,
			OpenBrowser: true,
			BrowserOpener: func(url string) error {
				opened <- url
				return nil
			},
			Out:     &out1,
			ErrOut:  &errOut1,
			OnReady: func(bound string) { ready <- bound },
		})
	}()

	select {
	case <-ready:
	case err := <-done1:
		t.Fatalf("first instance exited early: %v (%s)", err, errOut1.String())
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for standalone server")
	}

	firstURL := <-opened
	if !strings.HasPrefix(firstURL, "http://localhost:") {
		t.Fatalf("unexpected opened url: %q", firstURL)
	}

	// Verify static page and health headers on running standalone server.
	resp, err := localProbeClient(2 * time.Second).Get("http://" + addr + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "/assets/main.js") || resp.Header.Get("X-Rename-Studio-Instance") == "" {
		t.Fatalf("unexpected root response: status=%d headers=%v", resp.StatusCode, resp.Header)
	}

	// Second launch on the same port and runtime directory should reuse the instance.
	var out2, errOut2 bytes.Buffer
	reopened := make(chan string, 1)
	err = RunWithOptions(t.Context(), Options{
		DataDir:     dataDir,
		RuntimeDir:  filepath.Join(dataDir, ".runtime"),
		LogLevel:    "INFO",
		ListenAddr:  addr,
		StaticFS:    static,
		Standalone:  true,
		OpenBrowser: true,
		BrowserOpener: func(url string) error {
			reopened <- url
			return nil
		},
		Out:    &out2,
		ErrOut: &errOut2,
	})
	if err != nil {
		t.Fatalf("expected reuse of running instance, got %v (%s)", err, errOut2.String())
	}
	if got := <-reopened; got != firstURL {
		t.Fatalf("reopened url = %q, want %q", got, firstURL)
	}
	if !strings.Contains(out2.String(), "already running") {
		t.Fatalf("expected already-running output, got %q", out2.String())
	}

	cancel()
	if err := <-done1; err != nil {
		t.Fatalf("shutdown failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, ".runtime", "session.json")); !os.IsNotExist(err) {
		t.Fatalf("expected session.json removed after shutdown, got %v", err)
	}
}

func TestRunStandaloneRejectsForeignPortOwner(t *testing.T) {
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "other service")
	}))
	defer foreign.Close()

	addr := strings.TrimPrefix(foreign.URL, "http://")
	tmp := t.TempDir()
	localRoot := filepath.Join(tmp, "files")
	if err := os.MkdirAll(localRoot, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCAL_STORAGE_ROOT", localRoot)
	t.Setenv("STORAGE_STATE_FILE", filepath.Join(tmp, "settings.json"))

	err := RunWithOptions(t.Context(), Options{
		DataDir:    tmp,
		RuntimeDir: filepath.Join(tmp, ".runtime"),
		ListenAddr: addr,
		StaticFS: fstest.MapFS{
			"index.html": {Data: []byte("<html></html>")},
		},
		Standalone: true,
		Out:        io.Discard,
		ErrOut:     io.Discard,
	})
	if err == nil || !strings.Contains(err.Error(), "listen") {
		t.Fatalf("expected port collision error, got %v", err)
	}
}
