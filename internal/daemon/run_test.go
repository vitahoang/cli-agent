//go:build !windows

package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func runDaemon(t *testing.T, ctx context.Context) (sock string, done chan error) {
	t.Helper()
	sock = filepath.Join(shortDir(t), "d", "daemon.sock")
	done = make(chan error, 1)
	go func() { done <- Run(ctx, RunOptions{Socket: sock}) }()
	eventually(t, "socket", func() bool { _, err := os.Stat(sock); return err == nil })
	return sock, done
}

func waitRun(t *testing.T, done chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
}

func TestRunPidFileAndStop(t *testing.T) {
	sock, done := runDaemon(t, context.Background())
	pidFile := filepath.Join(filepath.Dir(sock), "daemon.pid")
	eventually(t, "pid file", func() bool {
		b, _ := os.ReadFile(pidFile)
		return strings.TrimSpace(string(b)) == strconv.Itoa(os.Getpid())
	})
	h := &harness{t: t, sock: sock}
	if _, end := h.do(Request{V: Version, Op: OpStop}); !end.OK {
		t.Fatalf("stop %+v", end)
	}
	waitRun(t, done)
	for _, p := range []string{sock, pidFile} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s left behind: %v", p, err)
		}
	}
}

func TestRunRefusesSecondDaemon(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	sock, done := runDaemon(t, ctx)
	if err := Run(context.Background(), RunOptions{Socket: sock}); err != ErrRunning {
		t.Fatalf("second Run: %v", err)
	}
	cancel()
	waitRun(t, done)
}

// Item 5: two daemons starting at once over a stale socket: exactly one
// refuses with ErrRunning, the other keeps a working socket.
func TestRunConcurrentStartOneWins(t *testing.T) {
	for i := 0; i < 10; i++ {
		dir := filepath.Join(shortDir(t), "d")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		sock := filepath.Join(dir, "daemon.sock")
		stale, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		stale.(*net.UnixListener).SetUnlinkOnClose(false)
		stale.Close()

		ctx, cancel := context.WithCancel(context.Background())
		errs := make(chan error, 2)
		start := make(chan struct{})
		for j := 0; j < 2; j++ {
			go func() { <-start; errs <- Run(ctx, RunOptions{Socket: sock}) }()
		}
		close(start)
		select {
		case err := <-errs:
			if !errors.Is(err, ErrRunning) {
				cancel()
				t.Fatalf("round %d: loser got %v", i, err)
			}
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatalf("round %d: neither daemon refused", i)
		}
		eventually(t, "winner's socket", func() bool {
			c, err := net.Dial("unix", sock)
			if err == nil {
				c.Close()
			}
			return err == nil
		})
		h := &harness{t: t, sock: sock}
		if st := h.status(); len(st) != 0 {
			t.Fatalf("status %+v", st)
		}
		cancel()
		waitRun(t, errs)
		if _, err := os.Lstat(sock); !os.IsNotExist(err) {
			t.Fatalf("socket left behind: %v", err)
		}
	}
}

func TestRunSIGTERM(t *testing.T) {
	_, done := runDaemon(t, context.Background())
	time.Sleep(50 * time.Millisecond) // signal handler installed before the socket appears; be safe
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitRun(t, done)
}
