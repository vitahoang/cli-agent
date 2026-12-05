package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Build identifies the binary a daemon (or a client) runs: its version
// (main.version), its executable's path and that file's modification time.
// A client compares its own with the daemon's (status) and asks for an
// upgrade when NeedsUpgrade says so, so a rebuild in place counts even
// when the version string did not change (dev builds).
type Build struct {
	Version string    `json:"version"`
	Exe     string    `json:"exe"`
	ModTime time.Time `json:"mtime"`
	PID     int       `json:"pid,omitempty"` // the daemon's; not part of the identity
}

// SelfBuild is the running binary's Build, with version its main.version.
// Exe has symlinks resolved. On Linux the modification time is the running
// file's (/proc/self/exe), not that of a newer file installed at the same
// path since: a client started before a rebuild must not take itself for
// the new build. PID is the current process's.
func SelfBuild(version string) Build {
	b := Build{Version: version, PID: os.Getpid()}
	exe, err := os.Executable()
	if err != nil {
		return b
	}
	exe = strings.TrimSuffix(exe, " (deleted)")
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	b.Exe = exe
	stat := exe
	if runtime.GOOS == "linux" {
		stat = "/proc/self/exe"
	}
	if fi, err := os.Stat(stat); err == nil {
		b.ModTime = fi.ModTime()
	}
	return b
}

// DevBuild reports whether version is a development build's (the default
// "dev", or a describe string marked dev or dirty).
func DevBuild(version string) bool {
	return version == "" || version == "dev" || strings.Contains(version, "dev") || strings.Contains(version, "dirty")
}

// NeedsUpgrade reports whether a client built as me should replace a
// daemon built as d, both speaking the same protocol (spec 2026-12-04
// §12.7, §12.9):
//
//   - a daemon that reports no build predates the upgrade op: replace it;
//   - a client that cannot tell its own build replaces nothing;
//   - same executable path: replace when our file is newer than the one the
//     daemon runs (a rebuild or reinstall in place), or as old but of
//     another version; never when the daemon runs the newer file (we are
//     the stale one: a client started before the rebuild);
//   - another path: a dev build never replaces it (two checkouts would
//     replace each other's daemon all day); a release build replaces a
//     daemon of another version.
func NeedsUpgrade(me, d Build) bool {
	switch {
	case d.Exe == "":
		return true
	case me.Exe == "":
		return false
	case me.Exe == d.Exe:
		return me.ModTime.After(d.ModTime) || me.ModTime.Equal(d.ModTime) && me.Version != d.Version
	case DevBuild(me.Version):
		return false
	}
	return me.Version != d.Version
}
