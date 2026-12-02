//go:build windows

package daemon

import (
	"context"
	"errors"
)

// ErrUnsupported: the daemon needs unix sockets; Windows (named pipes)
// comes with M2 and uses the cold path until then.
var ErrUnsupported = errors.New("daemon: not supported on windows yet")

// Run returns ErrUnsupported on Windows.
func Run(context.Context, RunOptions) error { return ErrUnsupported }
