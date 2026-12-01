//go:build !windows

// Package proc starts child processes in their own process group so a
// Ctrl+C can be forwarded to the whole tree.
package proc

import (
	"os"
	"os/exec"
	"syscall"
)

// Start starts cmd in a new process group.
func Start(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	platformAttrs(cmd.SysProcAttr)
	return cmd.Start()
}

// Interrupt sends SIGINT to the child's process group.
func Interrupt(p *os.Process) error { return syscall.Kill(-p.Pid, syscall.SIGINT) }

// Kill sends SIGKILL to the child's process group.
func Kill(p *os.Process) error { return syscall.Kill(-p.Pid, syscall.SIGKILL) }
