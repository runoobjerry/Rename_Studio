//go:build windows && release

package main

import "github.com/runoobjerry/Rename_Studio_Go/backend/internal/tray"

const useDesktopTray = true

func showStartupError(err error, logDir string, suppressDialog bool) {
	if suppressDialog {
		return
	}
	tray.ShowStartupError(err, logDir)
}
