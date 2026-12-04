//go:build !windows

package main

import (
	"os"
	"os/exec"
)

type smokeStopper func() error

func configureSmokeCommand(cmd *exec.Cmd) (smokeStopper, error) {
	return func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Signal(os.Interrupt)
	}, nil
}
