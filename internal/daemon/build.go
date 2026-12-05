package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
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
// daemon built as d, both speaking the same protocol, when the daemon
// reports a build at all (one reporting none predates the upgrade op and is
// replaced: ProbeResult.Stale) (spec 2026-12-04 §12.7, §12.9):
//
//   - either side cannot tell its executable: replace nothing (else it
//     would be replaced on every command);
//   - same executable path: replace when our file is newer than the one the
//     daemon runs (a rebuild or reinstall in place), or as old but of
//     another version; never when the daemon runs the newer file (we are
//     the stale one: a client started before the rebuild);
//   - another path: a dev build never replaces it (two checkouts would
//     replace each other's daemon all day); a release build replaces it
//     only when its version is strictly newer by order (CompareVersions),
//     so two installs of different versions never take turns replacing
//     each other; equal or unparsable versions replace nothing.
func NeedsUpgrade(me, d Build) bool {
	switch {
	case me.Exe == "", d.Exe == "":
		return false
	case me.Exe == d.Exe:
		return me.ModTime.After(d.ModTime) || me.ModTime.Equal(d.ModTime) && me.Version != d.Version
	case DevBuild(me.Version):
		return false
	}
	c, ok := CompareVersions(me.Version, d.Version)
	return ok && c > 0
}

// CompareVersions orders two release versions, semver-like: an optional
// "v", dot-separated numbers (compared numerically, missing ones count as
// 0), then an optional "-prerelease" (a version with one sorts before the
// same one without; two prereleases compare as strings). "+build" metadata
// is ignored. ok is false when either is not of that form.
func CompareVersions(a, b string) (c int, ok bool) {
	pa, ra, okA := parseVersion(a)
	pb, rb, okB := parseVersion(b)
	if !okA || !okB {
		return 0, false
	}
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			if x < y {
				return -1, true
			}
			return 1, true
		}
	}
	switch {
	case ra == rb:
		return 0, true
	case ra == "":
		return 1, true
	case rb == "":
		return -1, true
	}
	return strings.Compare(ra, rb), true
}

func parseVersion(v string) (nums []int, pre string, ok bool) {
	v = strings.TrimPrefix(v, "v")
	v, _, _ = strings.Cut(v, "+")
	v, pre, _ = strings.Cut(v, "-")
	if v == "" {
		return nil, "", false
	}
	for _, f := range strings.Split(v, ".") {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 {
			return nil, "", false
		}
		nums = append(nums, n)
	}
	return nums, pre, true
}
