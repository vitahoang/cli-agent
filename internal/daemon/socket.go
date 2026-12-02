package daemon

import (
	"errors"
	"path/filepath"

	"github.com/cli-agent/cli-agent/internal/session"
)

// ErrRunning means another daemon already answers on the socket.
var ErrRunning = errors.New("daemon: already running")

// SocketPath is $XDG_RUNTIME_DIR/cli-agent/daemon.sock, or, without an
// absolute XDG_RUNTIME_DIR, daemon.sock in cli-agent's state dir (the parent
// of the session store). Unix socket paths are limited to ~104 bytes.
func SocketPath(getenv func(string) string, goos string) string {
	if rt := getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(rt) && goos != "windows" {
		return filepath.Join(rt, "cli-agent", "daemon.sock")
	}
	home := getenv("HOME")
	if goos == "windows" {
		home = getenv("USERPROFILE")
	}
	return filepath.Join(filepath.Dir(session.DefaultDir(getenv, goos, home)), "daemon.sock")
}
