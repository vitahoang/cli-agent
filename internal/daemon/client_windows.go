//go:build windows

package daemon

import "context"

func lockSpawn(context.Context, string) (func(), error) { return nil, ErrUnsupported }

func daemonLockHeld(string) bool { return false }
