//go:build !linux && !windows

package proc

import "syscall"

func platformAttrs(*syscall.SysProcAttr) {}
