//go:build !windows

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// spawnLockWait bounds the wait for the spawn lock. Its holder may poll for
// a starting daemon for up to RestartWait (the end of a drain), and the
// clients queued behind it must not give up first.
const spawnLockWait = RestartWait + time.Second

// lockSpawn takes an exclusive flock on path, polling until ctx ends or
// spawnLockWait passes. The kernel releases it if the process dies.
func lockSpawn(ctx context.Context, path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(spawnLockWait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) || time.Now().After(deadline) {
			f.Close()
			if err == nil || errors.Is(err, syscall.EWOULDBLOCK) {
				err = errors.New("daemon: timed out waiting for the spawn lock")
			}
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// daemonLockHeld reports whether some process holds the daemon lock in dir
// (a daemon running, stopping, or about to listen). It tries the lock
// without blocking and releases it at once if it got it (a daemon starting
// meanwhile just retries, see flockWaiting).
func daemonLockHeld(dir string) bool {
	f, err := os.OpenFile(filepath.Join(dir, LockName), os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return false
	}
	return errors.Is(err, syscall.EWOULDBLOCK)
}
