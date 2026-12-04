package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"github.com/vitahoang/cli-agent/internal/session"
)

// ErrRunning means another daemon already answers on the socket.
var ErrRunning = errors.New("daemon: already running")

// MaxSocketPath is the longest preferred socket path used as is. The OS
// limit is ~104 bytes (macOS) / 108 (Linux); a longer path cannot be bound or
// dialled ("invalid argument"), so it falls back to FallbackSocket.
const MaxSocketPath = 100

// SocketInfo says which socket path is in use and why.
type SocketInfo struct {
	Path      string // the path every client and the daemon use
	Preferred string // the path before the length rule
	FellBack  bool   // Path is the /tmp fallback because Preferred was too long
}

// FallbackSocket is /tmp/cli-agent-<uid>/daemon.sock.
func FallbackSocket(uid int) string {
	return "/tmp/cli-agent-" + strconv.Itoa(uid) + "/daemon.sock"
}

// ResolveSocket computes the socket path. Preferred is
// $XDG_RUNTIME_DIR/cli-agent/daemon.sock, or, without an absolute
// XDG_RUNTIME_DIR, daemon.sock in cli-agent's state dir (the parent of the
// session store). A preferred path longer than MaxSocketPath bytes is
// replaced by FallbackSocket(uid). It is a pure function of its inputs, so
// every client computes the same path. The fallback directory is subject to
// the same ownership, 0700 and lock rules as any socket directory.
func ResolveSocket(getenv func(string) string, goos string, uid int) SocketInfo {
	var pref string
	if rt := getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(rt) && goos != "windows" {
		pref = filepath.Join(rt, "cli-agent", "daemon.sock")
	} else {
		home := getenv("HOME")
		if goos == "windows" {
			home = getenv("USERPROFILE")
		}
		pref = filepath.Join(filepath.Dir(session.DefaultDir(getenv, goos, home)), "daemon.sock")
	}
	if len(pref) > MaxSocketPath && goos != "windows" {
		return SocketInfo{Path: FallbackSocket(uid), Preferred: pref, FellBack: true}
	}
	return SocketInfo{Path: pref, Preferred: pref}
}

// SocketPath is ResolveSocket(...).Path for the current user.
func SocketPath(getenv func(string) string, goos string) string {
	return ResolveSocket(getenv, goos, os.Getuid()).Path
}
