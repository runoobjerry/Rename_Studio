//go:build windows

package main

import (
	"os/exec"
	"sync"
)

type smokeStopper func() error

// configureSmokeCommand stops the GUI-subsystem release executable cleanly by
// closing its stdin pipe, since console Ctrl events do not reach -H=windowsgui processes.
func configureSmokeCommand(cmd *exec.Cmd) (smokeStopper, error) {
	cmd.Args = append(cmd.Args, "--exit-on-stdin-eof")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	return sync.OnceValue(stdin.Close), nil
}
