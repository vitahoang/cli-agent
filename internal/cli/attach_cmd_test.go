//go:build linux || darwin || freebsd || netbsd || openbsd

package cli

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAttachIsHiddenFromUsage(t *testing.T) {
	var out, errs bytes.Buffer
	NewRoot("v").Run([]string{"help"}, Env{Stdout: &out, Stderr: &errs})
	if strings.Contains(out.String(), "attach") {
		t.Errorf("usage lists the hidden command:\n%s", out.String())
	}
}

func TestAttachUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"attach"}, {"attach", "--turn-dir", t.TempDir(), "--color", "red"}, {"attach", "--turn-dir", t.TempDir(), "x"}} {
		var out, errs bytes.Buffer
		if rc := NewRoot("v").Run(args, Env{Stdout: &out, Stderr: &errs}); rc != 2 {
			t.Errorf("%v: rc = %d, want 2", args, rc)
		}
	}
}

// ttyReadableRetry calls ttyReadable, retrying while select is interrupted by
// a signal: the Go runtime sends SIGURG for goroutine preemption, and select
// returns EINTR then. attach's key loop treats EINTR the same way.
func ttyReadableRetry(fd int, d time.Duration) (bool, error) {
	for {
		ok, err := ttyReadable(fd, d)
		if !errors.Is(err, syscall.EINTR) {
			return ok, err
		}
	}
}

// ttyReadable times out without input and reports input when there is some
// (it backs attach's key loop; select, since macOS poll() ignores ttys).
func TestTTYReadable(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	start := time.Now()
	ok, err := ttyReadableRetry(int(r.Fd()), 30*time.Millisecond)
	if err != nil || ok {
		t.Fatalf("no input: got %v, %v", ok, err)
	}
	if time.Since(start) < 20*time.Millisecond {
		t.Fatalf("returned before the timeout")
	}
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	ok, err = ttyReadableRetry(int(r.Fd()), time.Second)
	if err != nil || !ok {
		t.Fatalf("with input: got %v, %v", ok, err)
	}
}
