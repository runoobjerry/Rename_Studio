package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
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
)

const Address = "127.0.0.1:8000"

// Run owns the listener, storage manager, HTTP server, and development log session.
func Run(ctx context.Context, backendDir, logLevel string) (err error) {
	folderpicker.EnableProcessHiDPI()
	settings, err := config.Load(backendDir, provider.DefaultWriteLimits())
	if err != nil {
		return err
	}
	session, logErr := logging.Open(filepath.Join(filepath.Dir(backendDir), ".runtime"), logLevel)
	if logErr != nil {
		fmt.Fprintln(os.Stderr, "Development log directory is unavailable.")
	} else if session.Path != "" {
		fmt.Fprintln(os.Stdout, "Development log:", session.Path)
	}
	defer func() { err = errors.Join(err, session.Close()) }()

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
	previewSvc := rename.NewPreviewService(storages, directories, rename.RegistryEngine{Registry: ruleRegistry}, previews, rename.ServiceOptions{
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
	listener, err := net.Listen("tcp4", Address)
	if err != nil {
		return err
	}
	session.Logger.Printf(slog.LevelInfo, "App", "Development server process started version=1.0.0-alpha4")
	defer session.Logger.Printf(slog.LevelInfo, "App", "Development server process stopped")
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
			httpapi.WithRedirectURI(settings.StorageRedirectURI),
		),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		// net/http diagnostics can include request bytes or exception text.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	return serve(ctx, server, listener, func() {
		writes.CloseAdmissions()
		dispatchGrace = time.AfterFunc(10*time.Second, writes.StopDispatch)
	})
}

func serve(ctx context.Context, server *http.Server, listener net.Listener, beforeShutdown func()) error {
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	var serveErr error
	select {
	case serveErr = <-done:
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
	if serveErr == nil {
		serveErr = <-done
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(err, serveErr)
}
