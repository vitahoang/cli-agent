//go:build linux

package cli

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// slowOnce runs hook at the first write: the turn moves on while attach is
// busy showing.
type slowOnce struct {
	b     *safeBuf
	first bool
	hook  func()
}

func (s *slowOnce) Write(p []byte) (int, error) {
	if !s.first {
		s.first = true
		s.hook()
	}
	return s.b.Write(p)
}

func rawWait(t *testing.T, r *attachRig) {
	t.Helper()
	waitUntil(t, "raw mode", func() bool { return termios(t, r.slave).Lflag&unix.ISIG == 0 })
}

func deadPid(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// 1. The turn ends and exits while attach is busy in show().
func TestAttachEndDuringShowIsNotGone(t *testing.T) {
	r := newRig(t)
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r.running(cmd.Process.Pid)
	r.say("big replay\n")
	r.opts.out = &slowOnce{b: r.out, hook: func() {
		r.ended(5)
		cmd.Process.Kill()
		cmd.Wait()
	}}
	rc := r.wait(r.start())
	if rc != 5 {
		t.Errorf("rc = %d, want the turn's 5 (stderr %q)", rc, r.errs.String())
	}
}

// 2. Detach pressed after the turn already ended: it is an end, not a detach.
func TestAttachDetachAfterEndIsAnEnd(t *testing.T) {
	r := newRig(t)
	r.running(1) // init: always alive
	r.opts.poll = 300 * time.Millisecond
	r.say("x\n")
	ch := r.start()
	rawWait(t, r)
	r.ended(4)
	r.type_("\x00")
	rc := r.wait(ch)
	st, _ := r.dir.Status()
	if rc != 4 || st.Detached {
		t.Errorf("rc=%d detached=%v, want 4 and not detached", rc, st.Detached)
	}
}

// 3. --pid: a status of an earlier turn is "not started yet".
func TestAttachPidIgnoresStaleStatusAndOut(t *testing.T) {
	r := newRig(t)
	pid, _ := sigChild(t)
	r.opts.pid = pid
	r.say("old\n") // out of turn 77
	r.status(func(s *turnfile.Status) { s.PID = 1; s.ID = 77; s.State = turnfile.Ended; s.Exit = 9 })
	ch := r.start()
	time.Sleep(60 * time.Millisecond)
	select {
	case rc := <-ch:
		t.Fatalf("attach returned %d on a stale status", rc)
	default:
	}
	if r.out.String() != "" {
		t.Fatalf("stale output shown: %q", r.out.String())
	}
	// the new turn: its status is ours, but its out is not written yet
	r.status(func(s *turnfile.Status) { s.PID = pid; s.ID = 78; s.State = turnfile.Running; s.Exit = 0 })
	time.Sleep(60 * time.Millisecond)
	if r.out.String() != "" {
		t.Fatalf("out of the previous turn shown: %q", r.out.String())
	}
	w, err := r.dir.CreateOut(78)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Write([]byte("new\n"))
	waitUntil(t, "new output", func() bool { return r.out.String() == "new\n" })
	r.status(func(s *turnfile.Status) { s.State = turnfile.Ended; s.Exit = 2 })
	if rc := r.wait(ch); rc != 2 {
		t.Errorf("rc = %d, want 2", rc)
	}
}

func TestAttachPidDeadAndNoMatchingStatusEndsAfterGrace(t *testing.T) {
	r := newRig(t)
	r.opts.pid = deadPid(t)
	r.status(func(s *turnfile.Status) { s.PID = 1; s.State = turnfile.Ended; s.Exit = 9 })
	if rc := r.wait(r.start()); rc != 1 {
		t.Errorf("rc = %d, want 1", rc)
	}
}

func TestAttachPidAliveKeepsWaitingForItsStatus(t *testing.T) {
	r := newRig(t)
	pid, _ := sigChild(t)
	r.opts.pid = pid
	ch := r.start()
	rawWait(t, r)
	time.Sleep(3 * r.opts.grace)
	select {
	case rc := <-ch:
		t.Fatalf("attach gave up (rc %d) on a live turn that has no status yet", rc)
	default:
	}
	r.type_("\x00")
	if rc := r.wait(ch); rc != 10 {
		t.Errorf("rc = %d, want 10", rc)
	}
}

// 5. A recycled pid (a process much younger than the turn) is not the turn.
func TestAttachRecycledPidIsGone(t *testing.T) {
	r := newRig(t)
	r.status(func(s *turnfile.Status) {
		s.PID = os.Getpid() // alive, but started long after "the turn"
		s.State = turnfile.Running
		s.Started = time.Now().Add(-time.Hour).Unix()
	})
	if rc := r.wait(r.start()); rc != 1 {
		t.Errorf("rc = %d, want 1", rc)
	}
	if !strings.Contains(r.errs.String(), "gone") {
		t.Errorf("stderr %q", r.errs.String())
	}
}

func TestPidStartMatches(t *testing.T) {
	cmd := exec.Command("sleep", "30") // fresh: the test binary itself may be old
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	pid, now := cmd.Process.Pid, time.Now().Unix()
	if !pidStartMatches(pid, now) {
		t.Error("a process just started does not match a turn that started now")
	}
	if pidStartMatches(pid, now-3600) {
		t.Error("a process just started matches a turn that started an hour ago")
	}
	if !pidStartMatches(pid, 0) {
		t.Error("unknown start time must match")
	}
}

// 6. Signals, a hangup, and a failing stdout.
func TestAttachSIGINTAndSIGQUITRestoreTTY(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGQUIT} {
		r := newRig(t)
		sigs := make(chan os.Signal, 1)
		r.opts.signals = sigs
		r.running(os.Getpid())
		before := termios(t, r.slave)
		ch := r.start()
		rawWait(t, r)
		sigs <- sig
		if rc := r.wait(ch); rc != 128+int(sig) {
			t.Errorf("%v: rc = %d", sig, rc)
		}
		if termios(t, r.slave) != before {
			t.Errorf("%v: tty not restored", sig)
		}
	}
}

// 8. The terminal hanging up is a SIGHUP: not detached, seen saved, 129.
func TestAttachTTYHangupIs129NotDetached(t *testing.T) {
	r := newRig(t)
	r.running(os.Getpid())
	r.say("abc")
	ch := r.start()
	rawWait(t, r)
	waitUntil(t, "replay", func() bool { return r.out.String() == "abc" })
	r.master.Close()
	if rc := r.wait(ch); rc != 129 {
		t.Errorf("rc = %d, want 129", rc)
	}
	st, _ := r.dir.Status()
	if st.Detached {
		t.Error("detached set on a hangup")
	}
	if off, _ := r.dir.Seen(); off != 3 {
		t.Errorf("seen = %d, want 3", off)
	}
}

type failWriter struct{ n int }

func (f *failWriter) Write(p []byte) (int, error) {
	if len(p) > f.n {
		n := f.n
		f.n = 0
		return n, errors.New("broken pipe")
	}
	f.n -= len(p)
	return len(p), nil
}

func TestAttachWriteErrorDoesNotAdvanceSeenAndEndsLikeHangup(t *testing.T) {
	r := newRig(t)
	r.running(os.Getpid())
	r.say("0123456789")
	r.opts.out = &failWriter{n: 4}
	rc := r.wait(r.start())
	if rc != 129 {
		t.Errorf("rc = %d, want 129", rc)
	}
	if off, _ := r.dir.Seen(); off != 4 {
		t.Errorf("seen = %d, want 4 (what was written)", off)
	}
	if st, _ := r.dir.Status(); st.Detached {
		t.Error("detached set")
	}
}

// 7. A detach never leaves a half escape sequence or character on screen,
// and "seen" stays before it so a later replay shows it whole.
func TestAttachHoldsBackPartialSequenceAtDetach(t *testing.T) {
	for _, c := range []struct{ name, text, shown string }{
		{"osc", "hello\x1b]8;;http://exa", "hello"},
		{"csi", "hello\x1b[3", "hello"},
		{"lone esc", "hello\x1b", "hello"},
		{"osc ending in esc", "hello\x1b]0;t\x1b", "hello"},
		{"utf8", "hi \xc3", "hi "},
		{"complete osc", "a\x1b]0;t\a", "a\x1b]0;t\a"},
		{"complete csi and utf8", "a\x1b[31m\xc3\xa9", "a\x1b[31m\xc3\xa9"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.opts.semantic = true
			r.running(os.Getpid())
			r.say(c.text)
			ch := r.start()
			rawWait(t, r)
			time.Sleep(30 * time.Millisecond)
			r.type_("\x00")
			if rc := r.wait(ch); rc != 10 {
				t.Fatalf("rc = %d", rc)
			}
			want := "\x1b]133;C\a" + c.shown + "\x1b]133;D;0\a"
			if got := r.out.String(); got != want {
				t.Errorf("output %q, want %q", got, want)
			}
			if off, _ := r.dir.Seen(); off != int64(len(c.shown)) {
				t.Errorf("seen = %d, want %d", off, len(c.shown))
			}
		})
	}
}
