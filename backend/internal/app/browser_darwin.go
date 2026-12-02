//go:build darwin

package app

import "os/exec"

func openBrowser(url string) error {
	return exec.Command("/usr/bin/open", url).Run()
}
