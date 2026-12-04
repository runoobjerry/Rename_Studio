package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/app"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/tray"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/webui"
)

type cliFlags struct {
	debug          bool
	noLog          bool
	noBrowser      bool
	exitOnStdinEOF bool
	dataDir        string
}

type launchPlan struct {
	dataDir     string
	runtimeDir  string
	logLevel    string
	standalone  bool
	openBrowser bool
}

func main() {
	debug := flag.Bool("debug", false, "include debug messages in the log file")
	noLog := flag.Bool("no-log", false, "disable file log output")
	noBrowser := flag.Bool("no-browser", false, "do not automatically open the WebUI in a browser")
	exitOnStdinEOF := flag.Bool("exit-on-stdin-eof", false, "shut down cleanly when standard input reaches EOF")
	dataDir := flag.String("data-dir", "", "directory for settings.json, optional .env/cache/provider overrides, and .runtime")
	flag.Parse()

	if (*debug && *noLog) || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}

	flags := cliFlags{
		debug:          *debug,
		noLog:          *noLog,
		noBrowser:      *noBrowser,
		exitOnStdinEOF: *exitOnStdinEOF,
		dataDir:        *dataDir,
	}

	plan, err := run(flags)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Rename Studio:", err)
		if useDesktopTray {
			logDir := ""
			if plan.runtimeDir != "" {
				logDir = filepath.Join(plan.runtimeDir, "logs")
			}
			showStartupError(err, logDir, flags.exitOnStdinEOF)
		} else if plan.standalone && isInteractiveStdin() {
			waitForEnter()
		}
		os.Exit(1)
	}
}

func run(flags cliFlags) (launchPlan, error) {
	plan, err := resolveLaunchPlan(flags, webui.IsRelease)
	if err != nil {
		return launchPlan{standalone: webui.IsRelease}, err
	}

	sigCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	ctx, cancel := context.WithCancel(sigCtx)
	defer cancel()

	if flags.exitOnStdinEOF {
		var cancelStdin context.CancelFunc
		ctx, cancelStdin = withStdinEOF(ctx, os.Stdin)
		defer cancelStdin()
	}

	var trayHandle *tray.Handle
	defer func() {
		trayHandle.Close()
	}()

	var onReady func(addr string)
	if useDesktopTray {
		onReady = func(addr string) {
			pageURL := app.StandalonePageURL(addr)
			handle, trayErr := tray.Start(tray.Options{
				Tooltip: "Rename Studio",
				OnOpen: func() {
					_ = app.OpenBrowser(pageURL)
				},
				OnQuit: cancel,
			})
			if trayErr == nil {
				trayHandle = handle
			}
		}
	}

	err = app.RunWithOptions(ctx, app.Options{
		DataDir:     plan.dataDir,
		RuntimeDir:  plan.runtimeDir,
		LogLevel:    plan.logLevel,
		StaticFS:    webui.Embedded(),
		Standalone:  plan.standalone,
		OpenBrowser: plan.openBrowser,
		OnReady:     onReady,
	})
	return plan, err
}

func withStdinEOF(parent context.Context, stdin io.Reader) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		_, _ = io.Copy(io.Discard, stdin)
		cancel()
	}()
	return ctx, cancel
}

func resolveLaunchPlan(flags cliFlags, isRelease bool) (launchPlan, error) {
	standalone := isRelease

	level := os.Getenv("RENAME_STUDIO_DEV_LOG_LEVEL")
	if flags.noLog {
		level = "OFF"
	} else if flags.debug {
		level = "DEBUG"
	}

	rawDataDir := flags.dataDir
	if rawDataDir == "" {
		rawDataDir = os.Getenv("RENAME_STUDIO_DATA_DIR")
	}

	var dataDir string
	if rawDataDir != "" {
		abs, err := filepath.Abs(rawDataDir)
		if err != nil {
			return launchPlan{}, err
		}
		dataDir = abs
	} else if isRelease {
		if runtime.GOOS == "darwin" {
			configDir, err := os.UserConfigDir()
			if err != nil {
				return launchPlan{}, err
			}
			dataDir = filepath.Join(configDir, "Rename Studio")
		} else {
			exe, err := os.Executable()
			if err != nil {
				return launchPlan{}, err
			}
			dataDir = filepath.Dir(exe)
		}
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			return launchPlan{}, err
		}
		dataDir = cwd
	}

	runtimeDir := filepath.Join(filepath.Dir(dataDir), ".runtime")
	if standalone {
		runtimeDir = filepath.Join(dataDir, ".runtime")
	}

	return launchPlan{
		dataDir:     dataDir,
		runtimeDir:  runtimeDir,
		logLevel:    level,
		standalone:  standalone,
		openBrowser: standalone && !flags.noBrowser,
	}, nil
}

func isInteractiveStdin() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func waitForEnter() {
	fmt.Fprint(os.Stderr, "Press Enter to close...")
	_, _ = bufio.NewReader(os.Stdin).ReadBytes('\n')
}
