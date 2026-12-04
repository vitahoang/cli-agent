//go:build !windows

package daemon

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestSocketPath(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cases := []struct {
		name string
		env  map[string]string
		goos string
		want string
	}{
		{"runtime dir", map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000", "HOME": "/home/u"}, "linux", "/run/user/1000/cli-agent/daemon.sock"},
		{"relative runtime dir ignored", map[string]string{"XDG_RUNTIME_DIR": "rel", "HOME": "/home/u"}, "linux", "/home/u/.local/state/cli-agent/daemon.sock"},
		{"state home", map[string]string{"XDG_STATE_HOME": "/s", "HOME": "/home/u"}, "linux", "/s/cli-agent/daemon.sock"},
		{"darwin default", map[string]string{"HOME": "/Users/u"}, "darwin", "/Users/u/.local/state/cli-agent/daemon.sock"},
	}
	for _, c := range cases {
		if got := SocketPath(env(c.env), c.goos); got != c.want {
			t.Errorf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}

func TestSocketPathFallsBackWhenTooLong(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	// "/cli-agent/daemon.sock" is 22 bytes: a 78-byte runtime dir gives exactly 100.
	ok := "/" + strings.Repeat("a", 77)
	long := ok + "b"
	if got := SocketPath(env(map[string]string{"XDG_RUNTIME_DIR": ok}), "linux"); len(got) != 100 || !strings.HasPrefix(got, ok) {
		t.Fatalf("100 bytes must stay preferred, got %d bytes: %s", len(got), got)
	}
	want := "/tmp/cli-agent-" + strconv.Itoa(os.Getuid()) + "/daemon.sock"
	if got := SocketPath(env(map[string]string{"XDG_RUNTIME_DIR": long}), "linux"); got != want {
		t.Fatalf("got %s want %s", got, want)
	}
	// the state-dir path is subject to the same rule
	home := "/" + strings.Repeat("h", 100)
	if got := SocketPath(env(map[string]string{"HOME": home}), "linux"); got != want {
		t.Fatalf("state fallback: got %s want %s", got, want)
	}
}

func TestResolveSocketReportsWhy(t *testing.T) {
	long := "/" + strings.Repeat("a", 90)
	r := ResolveSocket(func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return long
		}
		return ""
	}, "linux", 1234)
	if !r.FellBack || r.Path != "/tmp/cli-agent-1234/daemon.sock" || r.Preferred != long+"/cli-agent/daemon.sock" {
		t.Fatalf("%+v", r)
	}
	r = ResolveSocket(func(k string) string { return map[string]string{"XDG_RUNTIME_DIR": "/run/u"}[k] }, "linux", 1234)
	if r.FellBack || r.Path != "/run/u/cli-agent/daemon.sock" {
		t.Fatalf("%+v", r)
	}
}

// The fallback directory follows the same rules as any socket directory: a
// foreign-owned one is refused, a loose one is tightened to 0700.
func TestListenOnFallbackPathRules(t *testing.T) {
	dir := filepath.Join(shortDir(t), "cli-agent-x")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err := Listen(filepath.Join(dir, "daemon.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "cad")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestListenCreatesPrivateDir(t *testing.T) {
	path := filepath.Join(shortDir(t), "x", "daemon.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	fi, err := os.Stat(filepath.Dir(path))
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v %v", fi.Mode(), err)
	}
}

func TestListenTightensExistingDir(t *testing.T) {
	dir := filepath.Join(shortDir(t), "x")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err := Listen(filepath.Join(dir, "daemon.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", fi.Mode())
	}
}

func TestListenRemovesStaleSocket(t *testing.T) {
	path := filepath.Join(shortDir(t), "daemon.sock")
	// a socket file nobody listens on: bind, then close without unlinking
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	if _, err := os.Lstat(path); err != nil {
		t.Fatal("stale socket missing:", err)
	}
	ln2, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	ln2.Close()
}

func TestListenKeepsLiveSocket(t *testing.T) {
	path := filepath.Join(shortDir(t), "daemon.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, err := Listen(path); !errors.Is(err, ErrRunning) {
		t.Fatalf("second Listen: %v, want ErrRunning", err)
	}
	if c, err := net.Dial("unix", path); err != nil {
		t.Fatal("live socket removed:", err)
	} else {
		c.Close()
	}
}

// Item 5: the daemon.lock flock, not a connect probe, decides who runs.
func TestListenRefusedWhileLockHeld(t *testing.T) {
	old := lockWait
	lockWait = 200 * time.Millisecond
	t.Cleanup(func() { lockWait = old })
	dir := shortDir(t)
	f, err := os.OpenFile(filepath.Join(dir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if ln, err := Listen(filepath.Join(dir, "daemon.sock")); !errors.Is(err, ErrRunning) {
		if ln != nil {
			ln.Close()
		}
		t.Fatalf("Listen under a held lock: %v", err)
	}
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	ln, err := Listen(filepath.Join(dir, "daemon.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
}

// Closing removes the socket path only while it is still ours.
func TestListenCloseKeepsForeignSocket(t *testing.T) {
	path := filepath.Join(shortDir(t), "daemon.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	other, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	other.(*net.UnixListener).SetUnlinkOnClose(false)
	defer other.Close()
	ln.Close()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("foreign socket removed: %v", err)
	}
}

// A daemon that is stopping closes its socket first and releases the lock
// only after stopping its backends: its successor waits for the lock
// (version-mismatch restart) instead of giving up.
func TestListenWaitsForStoppingDaemonsLock(t *testing.T) {
	dir := shortDir(t)
	f, err := os.OpenFile(filepath.Join(dir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	fd := int(f.Fd())
	released := make(chan struct{})
	time.AfterFunc(500*time.Millisecond, func() { _ = unix.Flock(fd, unix.LOCK_UN); close(released) })
	defer func() { <-released }() // before f.Close
	start := time.Now()
	ln, err := Listen(filepath.Join(dir, "daemon.sock"))
	if err != nil {
		t.Fatalf("Listen: %v after %v", err, time.Since(start))
	}
	ln.Close()
}
