package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/app"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/webui"
)

type cliFlags struct {
	debug     bool
	noLog     bool
	noBrowser bool
	dataDir   string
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
	dataDir := flag.String("data-dir", "", "directory for settings.json, optional .env/cache/provider overrides, and .runtime")
	showVersion := flag.Bool("version", false, "print Rename Studio version and exit")
	flag.Parse()

	if *showVersion {
		if (*debug || *noLog || *noBrowser || *dataDir != "") || flag.NArg() != 0 {
			flag.Usage()
			os.Exit(2)
		}
		fmt.Println(app.VersionSummary())
		return
	}

	if (*debug && *noLog) || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}

	flags := cliFlags{
		debug:     *debug,
		noLog:     *noLog,
		noBrowser: *noBrowser,
		dataDir:   *dataDir,
	}

	standalone, err := run(flags)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Rename Studio:", err)
		if standalone && isInteractiveStdin() {
			waitForEnter()
		}
		os.Exit(1)
	}
}

func run(flags cliFlags) (bool, error) {
	plan, err := resolveLaunchPlan(flags, webui.IsRelease)
	if err != nil {
		return webui.IsRelease, err
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	err = app.RunWithOptions(ctx, app.Options{
		DataDir:     plan.dataDir,
		RuntimeDir:  plan.runtimeDir,
		LogLevel:    plan.logLevel,
		StaticFS:    webui.Embedded(),
		Standalone:  plan.standalone,
		OpenBrowser: plan.openBrowser,
	})
	return plan.standalone, err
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
		exe, err := os.Executable()
		if err != nil {
			return launchPlan{}, err
		}
		dataDir = filepath.Dir(exe)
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
