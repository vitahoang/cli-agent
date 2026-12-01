//go:build linux

package proc

import "syscall"

// platformAttrs makes the kernel kill the child if cli-agent dies (SIGKILL,
// OOM, ...), so no backend is left running unattended.
func platformAttrs(a *syscall.SysProcAttr) { a.Pdeathsig = syscall.SIGKILL }
