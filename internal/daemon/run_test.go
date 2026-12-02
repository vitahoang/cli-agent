//go:build !windows

package daemon

import (
	"context"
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

func TestRunSIGTERM(t *testing.T) {
	_, done := runDaemon(t, context.Background())
	time.Sleep(50 * time.Millisecond) // signal handler installed before the socket appears; be safe
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitRun(t, done)
}
