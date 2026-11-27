package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/app"
)

func main() {
	debug := flag.Bool("debug", false, "include debug messages in the development log")
	noLog := flag.Bool("no-log", false, "disable development log output")
	flag.Parse()
	if (*debug && *noLog) || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	level := os.Getenv("RENAME_STUDIO_DEV_LOG_LEVEL")
	if *noLog {
		level = "OFF"
	} else if *debug {
		level = "DEBUG"
	}
	if err := run(level); err != nil {
		fmt.Fprintln(os.Stderr, "Rename Studio:", err)
		os.Exit(1)
	}
}

func run(level string) error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return app.Run(ctx, dir, level)
}
