//go:build unix

package envtab

import (
	"errors"
	"syscall"
)

// alive reports whether process pid exists (a variable for tests). EPERM
// means it exists under another user: kept.
var alive = func(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
