//go:build !windows || !release

package main

const useDesktopTray = false

func showStartupError(error, string, bool) {}
