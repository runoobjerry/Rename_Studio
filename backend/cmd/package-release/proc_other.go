//go:build !windows

package main

import (
	"os"
	"os/exec"
)

func configureSmokeProcess(*exec.Cmd) {}

func interruptSmokeProcess(proc *os.Process) error {
	return proc.Signal(os.Interrupt)
}
