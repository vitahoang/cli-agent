//go:build !windows

package daemon

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// LockName is the lock file next to the socket. Whoever holds an exclusive
// flock on it is the daemon; it is never removed (unlinking a lock file
// would let two processes lock two different files).
const LockName = "daemon.lock"

// Listen prepares the socket's directory (created or tightened to 0700; it
// must be a real directory owned by us), takes the daemon lock
// (<dir>/daemon.lock, flock) and listens on path. If another process holds
// the lock, Listen returns ErrRunning (at once if a daemon answers on path,
// else after waiting lockWait for a stopping daemon to release it). Holding the lock, an existing socket
// file is removed unless a daemon answers on it (one started by an older
// build that did not lock), which also gives ErrRunning.
//
// Closing the returned listener stops listening, removes the socket file
// only if it is still the one this listener created (same inode: never a
// successor's), and releases the lock.
//
// (Not a bare alias of listen: Run needs the concrete *listener, and
// returning a nil *listener as a net.Listener would give a non-nil
// interface.)
func Listen(path string) (net.Listener, error) {
	l, err := listen(path)
	if err != nil {
		return nil, err
	}
	return l, nil
}

// lockWait is how long listen waits for the daemon lock while no daemon
// answers on the socket: a daemon that is stopping (a stop, or the end of
// an upgrade's drain) closes its socket first and releases the lock only
// after its warm processes have ended, which it waits for up to
// sessionsGoneWait (5 s; Claude's processes end within their 2 s grace
// period plus the kill). 7 s covers that with room for the rest of its
// shutdown; it is only ever spent while a daemon holds the lock without
// answering.
var lockWait = 7 * time.Second

// flockWaiting takes the exclusive daemon lock. Held by another process, it
// gives ErrRunning at once if a daemon answers on path, else retries for up
// to lockWait (then ErrRunning).
func flockWaiting(lock *os.File, path string) error {
	deadline := time.Now().Add(lockWait)
	for {
		err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, unix.EINTR):
			continue
		case !errors.Is(err, unix.EWOULDBLOCK):
			return err
		}
		if c, err := net.DialTimeout("unix", path, 200*time.Millisecond); err == nil {
			c.Close()
			return ErrRunning
		}
		if time.Now().After(deadline) {
			return ErrRunning
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// listener is a unix listener that owns the daemon lock.
type listener struct {
	*net.UnixListener
	path      string
	fi        os.FileInfo // the socket file as created
	lock      *os.File
	closeSock sync.Once
	closeAll  sync.Once
	err       error
}

func listen(path string) (*listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("daemon: %s is not a directory", dir)
	}
	// e.g. created by `sudo -E cli-agent ...` as root: we cannot use it;
	// warm sessions are unavailable (cold path) until it is removed.
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return nil, fmt.Errorf("daemon: %s is owned by uid %d", dir, st.Uid)
	}
	if fi.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, err
		}
	}
	lock, err := os.OpenFile(filepath.Join(dir, LockName), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := flockWaiting(lock, path); err != nil {
		lock.Close()
		return nil, err
	}
	fail := func(err error) (*listener, error) {
		lock.Close()
		return nil, err
	}
	if _, err := os.Lstat(path); err == nil {
		if c, err := net.DialTimeout("unix", path, 500*time.Millisecond); err == nil {
			c.Close()
			return fail(ErrRunning)
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fail(err)
		}
	}
	ul, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return fail(err)
	}
	ul.SetUnlinkOnClose(false) // Close removes the path itself, if still ours
	sfi, err := os.Lstat(path)
	if err == nil {
		err = os.Chmod(path, 0o600)
	}
	if err != nil {
		ul.Close()
		_ = os.Remove(path)
		return fail(err)
	}
	return &listener{UnixListener: ul, path: path, fi: sfi, lock: lock}, nil
}

// closeSocket stops listening and removes the socket file if it is ours.
func (l *listener) closeSocket() error {
	l.closeSock.Do(func() {
		l.err = l.UnixListener.Close()
		if fi, err := os.Lstat(l.path); err == nil && os.SameFile(fi, l.fi) {
			_ = os.Remove(l.path)
		}
	})
	return l.err
}

// Close closes the socket (see closeSocket) and releases the lock.
func (l *listener) Close() error {
	err := l.closeSocket()
	l.closeAll.Do(func() { l.lock.Close() })
	return err
}

// socketOnly is l as Serve sees it in Run: closing it keeps the lock, which
// Run releases only after Serve has stopped every warm process.
type socketOnly struct{ *listener }

func (s socketOnly) Close() error { return s.closeSocket() }
