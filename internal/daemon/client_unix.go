//go:build !windows

package daemon

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

// lockSpawn takes an exclusive flock on path, polling until ctx ends or a
// few seconds pass. The kernel releases it if the process dies.
func lockSpawn(ctx context.Context, path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(3 * time.Second)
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
