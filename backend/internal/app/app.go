package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/config"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/folderpicker"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/httpapi"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rules"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/webui"
)

const Address = "127.0.0.1:8000"

// Build metadata variables can be overridden at link time via -ldflags.
var (
	Version   = "1.0.0-alpha4"
	BuiltAt   = "unknown"
	GoVersion = ""
)

// BuildGoVersion returns the Go toolchain version injected at link time,
// falling back to runtime.Version() when unset.
func BuildGoVersion() string {
	if s := strings.TrimSpace(GoVersion); s != "" {
		return s
	}
	return runtime.Version()
}

// VersionSummary formats the human-readable version line for CLI output.
func VersionSummary() string {
	builtAt := strings.TrimSpace(BuiltAt)
	if builtAt == "" {
		builtAt = "unknown"
	}
	return fmt.Sprintf("Rename Studio %s (go=%s, built=%s)", Version, BuildGoVersion(), builtAt)
}

// Options configures application startup, data directories, and standalone
// WebUI release behavior.
type Options struct {
	DataDir       string
	RuntimeDir    string
	LogLevel      string
	ListenAddr    string
	StaticFS      fs.FS
	Standalone    bool
	OpenBrowser   bool
	BrowserOpener func(string) error
	Out           io.Writer
	ErrOut        io.Writer
	OnReady       func(addr string)
}

// RunWithOptions runs either the development API server or the standalone WebUI
// single-binary service according to opts.
func RunWithOptions(ctx context.Context, opts Options) (err error) {
	folderpicker.EnableProcessHiDPI()
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	errOut := opts.ErrOut
	if errOut == nil {
		errOut = os.Stderr
	}
	listenAddr := opts.ListenAddr
	if listenAddr == "" {
		listenAddr = Address
	}
	opener := opts.BrowserOpener
	if opener == nil {
		opener = openBrowser
	}

	if opts.StaticFS != nil {
		if err := webui.ValidateBuild(opts.StaticFS); err != nil {
			return err
		}
	}

	var settings config.Settings
	if opts.Standalone {
		settings, err = config.LoadStandalone(opts.DataDir, provider.DefaultWriteLimits())
	} else {
		settings, err = config.Load(opts.DataDir, provider.DefaultWriteLimits())
	}
	if err != nil {
		return err
	}

	listener, err := net.Listen("tcp4", listenAddr)
	if err != nil {
		if opts.Standalone && reuseRunningInstance(ctx, opts.RuntimeDir, "http://"+listenAddr, opts.StaticFS != nil) {
			pageURL := standalonePageURL(listenAddr)
			if opts.OpenBrowser {
				if openErr := opener(pageURL); openErr != nil {
					fmt.Fprintf(errOut, "Could not open the browser. Open %s manually.\n", pageURL)
				}
			}
			fmt.Fprintf(out, "Rename Studio is already running at %s\n", pageURL)
			return nil
		}
		return fmt.Errorf("listen %s (close the program using this port and try again): %w", listenAddr, err)
	}
	defer func() { _ = listener.Close() }()

	session, logErr := logging.Open(opts.RuntimeDir, opts.LogLevel)
	if logErr != nil {
		fmt.Fprintln(errOut, "Log directory is unavailable.")
	} else if !opts.Standalone && session.Path != "" {
		fmt.Fprintln(out, "Development log:", session.Path)
	}
	defer func() { err = errors.Join(err, session.Close()) }()

	instanceID := newInstanceID()
	if writeSession(opts.RuntimeDir, instanceID) {
		defer removeSession(opts.RuntimeDir, instanceID)
	}

	registry, err := provider.Registry(
		provider.WithRedirectURI(settings.StorageRedirectURI),
		provider.WithLogger(session.Logger),
	)
	if err != nil {
		return err
	}
	ruleRegistry, err := rules.NewRegistry()
	if err != nil {
		return err
	}

	dirCache := directory.NewCache(settings.DirectoryListings, directory.CacheOptions{
		Logger: session.Logger,
	})
	previews := rename.NewPreviewStore(rename.StoreOptions{})
	repo := statefile.New(settings.StorageStateFile, session.Logger)
	storages, err := storage.Bootstrap(registry, repo, settings.LocalStorageRoot, storage.ManagerOptions{
		CacheInvalidator: dirCache,
		OnReset:          previews.Clear,
		Logger:           session.Logger,
	})
	if err != nil {
		return err
	}

	directories := directory.NewService(storages, dirCache, directory.ServiceOptions{
		Logger: session.Logger,
	})
	previewSvc := rename.NewPreviewService(storages, directories, ruleRegistry, previews, rename.ServiceOptions{
		Logger: session.Logger,
	})
	writes := scheduler.New(settings.RenameWrites)
	executeSvc := rename.NewExecuteService(storages, directories, previews, previewSvc, writes, rename.ExecuteOptions{
		Logger: session.Logger,
	})
	singleSvc := rename.NewSingleRenameService(storages, directories, writes, rename.SingleOptions{
		Logger: session.Logger,
	})
	var dispatchGrace *time.Timer
	defer func() {
		if dispatchGrace != nil {
			// Accepted writes retain their own I/O and reconciliation deadlines.
			_ = writes.Wait(context.Background())
			dispatchGrace.Stop()
		}
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err = errors.Join(err, storages.Close(closeCtx))
	}()

	picker := folderpicker.NewService(storages, settings.LocalStorageRoot, nil)
	serverOpts := []httpapi.Option{
		httpapi.WithRedirectURI(settings.StorageRedirectURI),
		httpapi.WithInstanceMetadata(instanceID, Version),
	}
	if opts.StaticFS != nil {
		serverOpts = append(serverOpts, httpapi.WithStaticFS(opts.StaticFS))
	}

	if opts.Standalone {
		session.Logger.Printf(slog.LevelInfo, "App", "Application started version=%s go=%s built=%s", Version, BuildGoVersion(), BuiltAt)
		defer session.Logger.Printf(slog.LevelInfo, "App", "Application stopped")
	} else {
		session.Logger.Printf(slog.LevelInfo, "App", "Development server process started version=%s go=%s built=%s", Version, BuildGoVersion(), BuiltAt)
		defer session.Logger.Printf(slog.LevelInfo, "App", "Development server process stopped")
	}

	server := &http.Server{
		Handler: httpapi.New(
			settings.FrontendOrigin,
			storages,
			directories,
			ruleRegistry,
			picker,
			httpapi.RenameServices{
				Store:   previews,
				Preview: previewSvc,
				Execute: executeSvc,
				Single:  singleSvc,
			},
			session.Logger,
			serverOpts...,
		),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		// net/http diagnostics can include request bytes or exception text.
		ErrorLog: log.New(io.Discard, "", 0),
	}

	onReady := func(addr string) {
		if opts.Standalone {
			pageURL := standalonePageURL(addr)
			if opts.OpenBrowser {
				if openErr := opener(pageURL); openErr != nil {
					fmt.Fprintf(errOut, "Could not open the browser. Open %s manually.\n", pageURL)
				}
			}
			logDisplay := "Unavailable"
			if session.Path != "" {
				logDisplay = session.Path
			}
			sep := strings.Repeat("-", 40)
			fmt.Fprintf(out, "\n%s\nRename Studio %s is running\n\nOpen in browser: %s\nLog file: %s\n\nPress Ctrl+C to exit safely.\n%s\n\n", sep, Version, pageURL, logDisplay, sep)
		}
		if opts.OnReady != nil {
			opts.OnReady(addr)
		}
	}

	serveErr := serveWithReady(ctx, server, listener, func() {
		if opts.Standalone {
			fmt.Fprintln(out, "Stopping Rename Studio safely; waiting for active requests to finish...")
		}
		writes.CloseAdmissions()
		dispatchGrace = time.AfterFunc(10*time.Second, writes.StopDispatch)
	}, func() {
		onReady(listener.Addr().String())
	})
	if opts.Standalone && serveErr == nil {
		fmt.Fprintln(out, "Rename Studio stopped.")
	}
	return serveErr
}

func serve(ctx context.Context, server *http.Server, listener net.Listener, beforeShutdown func()) error {
	return serveWithReady(ctx, server, listener, beforeShutdown, nil)
}

func serveWithReady(ctx context.Context, server *http.Server, listener net.Listener, beforeShutdown func(), onReady func()) error {
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()

	if ctx.Err() == nil && onReady != nil {
		onReady()
	}

	var (
		serveErr error
		served   bool
	)
	select {
	case serveErr = <-done:
		served = true
	case <-ctx.Done():
	}
	if beforeShutdown != nil {
		beforeShutdown()
	}
	// A listener failure can also leave accepted connections in flight.
	stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := server.Shutdown(stop)
	if err != nil {
		err = errors.Join(err, server.Close())
	}
	if !served {
		serveErr = <-done
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(err, serveErr)
}

type sessionRecord struct {
	InstanceID string `json:"instance_id"`
	PID        int    `json:"pid"`
}

func newInstanceID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

func writeSession(runtimeDir, instanceID string) bool {
	if runtimeDir == "" {
		return false
	}
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		return false
	}
	data, err := json.Marshal(sessionRecord{InstanceID: instanceID, PID: os.Getpid()})
	if err != nil {
		return false
	}
	target := filepath.Join(runtimeDir, "session.json")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return false
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return false
	}
	return true
}

func removeSession(runtimeDir, instanceID string) {
	if runtimeDir == "" {
		return
	}
	target := filepath.Join(runtimeDir, "session.json")
	raw, err := os.ReadFile(target)
	if err != nil {
		return
	}
	var rec sessionRecord
	if json.Unmarshal(raw, &rec) == nil && rec.InstanceID == instanceID {
		_ = os.Remove(target)
	}
}

func reuseRunningInstance(ctx context.Context, runtimeDir, baseURL string, requirePage bool) bool {
	if runtimeDir == "" {
		return false
	}
	client := localProbeClient(2 * time.Second)
	for attempt := 0; attempt < 15; attempt++ {
		raw, err := os.ReadFile(filepath.Join(runtimeDir, "session.json"))
		if err == nil {
			var rec sessionRecord
			if json.Unmarshal(raw, &rec) == nil && rec.InstanceID != "" {
				healthy, mismatch := probeInstance(ctx, client, baseURL, rec.InstanceID, requirePage)
				if healthy {
					return true
				}
				if mismatch {
					return false
				}
			} else {
				return false
			}
		} else if attempt == 0 {
			// If no session file exists yet, fail fast when a non-Rename-Studio server responds.
			if req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/health", nil); reqErr == nil {
				if resp, respErr := client.Do(req); respErr == nil {
					hasHeader := resp.Header.Get("X-Rename-Studio-Instance") != ""
					_ = resp.Body.Close()
					if !hasHeader {
						return false
					}
				}
			}
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
	return false
}

func probeInstance(ctx context.Context, client *http.Client, baseURL, instanceID string, requirePage bool) (healthy bool, mismatch bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/health", nil)
	if err != nil {
		return false, true
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, false
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || readErr != nil {
		return false, true
	}
	if resp.Header.Get("X-Rename-Studio-Instance") != instanceID {
		return false, true
	}
	var payload struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(body, &payload) != nil || payload.Status != "ok" {
		return false, true
	}
	if requirePage {
		pageReq, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/", nil)
		if err != nil {
			return false, true
		}
		pageResp, err := client.Do(pageReq)
		if err != nil {
			return false, false
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(pageResp.Body, 1024))
		_ = pageResp.Body.Close()
		if pageResp.StatusCode != http.StatusOK || pageResp.Header.Get("X-Rename-Studio-Instance") != instanceID {
			return false, true
		}
	}
	return true, false
}

func localProbeClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		// Local readiness and reuse checks must bypass any system HTTP proxy.
		Transport: &http.Transport{Proxy: nil},
	}
}

func standalonePageURL(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return "http://localhost:8000"
	}
	return "http://localhost:" + port
}
