//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// interruptTimes collects the interrupts a tabWatch hands out for d.
func interruptTimes(w *tabWatch, d time.Duration) []time.Duration {
	var ts []time.Duration
	start := time.Now()
	deadline := time.After(d)
	for {
		select {
		case <-w.out:
			ts = append(ts, time.Since(start))
		case <-deadline:
			return ts
		}
	}
}

func deadPID(t *testing.T) int {
	t.Helper()
	p := helperParent(t)
	_ = p.Process.Kill()
	eventuallyT(t, "the helper to die", func() bool { return !procExists(p.Process.Pid) })
	return p.Process.Pid
}

// A dead parent is one event: one interrupt now, and the second one only after
// the abandon window, whatever the phase of the poll. It does not interrupt
// again on every poll.
func TestTabWatchParentDeathIsOneInterruptThenOneAfterTheWindow(t *testing.T) {
	w := startTabWatch(deadPID(t), nil)
	defer w.close()
	got := interruptTimes(w, abandonWait+1500*time.Millisecond)
	if len(got) != 2 {
		t.Fatalf("interrupts at %v, want exactly two", got)
	}
	if got[0] > 500*time.Millisecond {
		t.Fatalf("first interrupt at %v, want at once", got[0])
	}
	if d := got[1] - got[0]; d < abandonWait-100*time.Millisecond {
		t.Fatalf("second interrupt %v after the first, want >= %v", d, abandonWait)
	}
}

// A signal that says the tab is gone, followed by the parent's death, is still
// one first interrupt.
func TestTabWatchSignalThenParentDeathIsOneFirstInterrupt(t *testing.T) {
	extra := make(chan os.Signal, 1)
	extra <- syscall.SIGTERM
	w := startTabWatch(deadPID(t), extra)
	defer w.close()
	got := interruptTimes(w, abandonWait-300*time.Millisecond)
	if len(got) != 1 {
		t.Fatalf("interrupts at %v, want one inside the abandon window", got)
	}
}

// The status ends with 130 when the tab is gone, even if the backend had
// finished meanwhile, and out and seen go with it.
func TestTurnEndWithTabGoneForces130AndDeletesOut(t *testing.T) {
	d, _ := turnfile.Open(filepath.Join(t.TempDir(), "turn"))
	ts := newTurnStatus(d, os.Getpid(), 7, time.Now())
	w, _ := d.CreateOut(7)
	w.Write([]byte("hello"))
	w.Close()
	os.WriteFile(filepath.Join(d.Path(), "seen"), []byte("x"), 0o600)
	rc, detached, lost := ts.end(0, func() bool { return true })
	if rc != 130 || detached || !lost {
		t.Fatalf("rc=%d detached=%v lost=%v", rc, detached, lost)
	}
	if s := statusOf(t, d.Path()); s.State != turnfile.Ended || s.Exit != 130 {
		t.Fatalf("%+v", s)
	}
	if exists(d.OutPath()) || exists(filepath.Join(d.Path(), "seen")) {
		t.Fatal("out or seen left")
	}
}

// A newer turn in the folder is left alone: its status, out and seen stay.
func TestTurnEndLeavesANewerTurnsFilesAlone(t *testing.T) {
	d, _ := turnfile.Open(filepath.Join(t.TempDir(), "turn"))
	old := newTurnStatus(d, os.Getpid(), 1, time.Now())
	_ = newTurnStatus(d, os.Getpid()+1, 2, time.Now()) // the newer turn's fresh status
	w, _ := d.CreateOut(2)
	w.Write([]byte("new"))
	w.Close()
	os.WriteFile(filepath.Join(d.Path(), "seen"), []byte("x"), 0o600)
	old.end(1, func() bool { return true })
	if s := statusOf(t, d.Path()); s.ID != 2 || s.State != turnfile.Running {
		t.Fatalf("newer status changed: %+v", s)
	}
	if !exists(d.OutPath()) || !exists(filepath.Join(d.Path(), "seen")) {
		t.Fatal("the newer turn's files were deleted")
	}
}

// With no usable config the turn does not notify.
func TestTurnNoNotifyWithoutAConfig(t *testing.T) {
	a := newAskEnv(t)
	if err := os.WriteFile(a.cfg, []byte("[render]\nnotify = \"loud\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "turn")
	detachWhileRunning(t, dir, true)
	tty := filepath.Join(t.TempDir(), "tty")
	os.WriteFile(tty, nil, 0o600)
	if rc := a.run(turnArgs(dir, "--tty", tty, "--", "hi")...); rc == 0 {
		t.Fatal("a bad config should fail the turn")
	}
	if got, _ := os.ReadFile(tty); len(got) != 0 {
		t.Fatalf("notified: %q", got)
	}
}

// The notification reaches a real terminal device without making it the
// controlling terminal.
func TestTurnNotifyToAPty(t *testing.T) {
	master, slave := ptyPair(t)
	a := newAskEnv(t)
	os.WriteFile(a.cfg, []byte("[render]\nnotify = \"on\"\n"), 0o600)
	dir := filepath.Join(t.TempDir(), "turn")
	detachWhileRunning(t, dir, true)
	// the pty drain in ptyPair would eat the bytes: take over reading
	_ = master.SetReadDeadline(time.Now())
	time.Sleep(20 * time.Millisecond)
	_ = master.SetReadDeadline(time.Time{})
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 256)
		n, _ := master.Read(buf)
		got <- string(buf[:n])
	}()
	if rc := a.run(turnArgs(dir, "--tty", slave.Name(), "--", "hi")...); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	select {
	case s := <-got:
		if s != oscReady {
			t.Fatalf("pty got %q", s)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("nothing arrived on the pty")
	}
}

// Through the warm daemon: the tab going away interrupts the turn there too.
func TestTurnWarmParentDeathStopsAndDeletesOut(t *testing.T) {
	for _, kind := range []string{"slow", "ignore"} {
		t.Run(kind, func(t *testing.T) {
			w := newWarmEnv(t, kind)
			dir := filepath.Join(t.TempDir(), "turn")
			parent := helperParent(t)
			b := w.bg(turnArgs(dir, "--parent", strconv.Itoa(parent.Process.Pid), "--mode", "manual", "--", "hi")...)
			waitStatus(t, dir, "running", func(s turnfile.Status) bool { return s.State == turnfile.Running })
			time.Sleep(300 * time.Millisecond) // let the turn reach the daemon
			_ = parent.Process.Kill()
			if rc := b.wait(t, "the turn"); rc != exitInterrupted {
				t.Fatalf("rc=%d err=%q", rc, b.err.String())
			}
			if exists(filepath.Join(dir, "out")) {
				t.Fatal("out left")
			}
			if s := statusOf(t, dir); s.State != turnfile.Ended || s.Exit != exitInterrupted {
				t.Fatalf("%+v", s)
			}
		})
	}
}
