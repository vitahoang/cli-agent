//go:build windows

package cli

import "errors"

func spawnDaemon(Env) error { return errors.New("warm sessions are not supported on Windows yet") }
