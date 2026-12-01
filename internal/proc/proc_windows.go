//go:build windows

// Package proc starts child processes so a Ctrl+C can be forwarded to them.
package proc

import (
	"os"
	"os/exec"
)

// Start starts cmd. TODO(M2): job objects so the whole tree is killed.
func Start(cmd *exec.Cmd) error { return cmd.Start() }

// Interrupt stops the child; Windows cannot deliver SIGINT to it, so it kills.
func Interrupt(p *os.Process) error { return p.Kill() }

// Kill kills the child. TODO(M2): job objects.
func Kill(p *os.Process) error { return p.Kill() }
