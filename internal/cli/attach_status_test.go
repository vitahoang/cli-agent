//go:build linux

package cli

import (
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// The in-stream status line while following (spec §7.9, §7.17): drawn from
// status.json with the foreground renderer's wording and frames, cleared
// before output and before leaving, never part of out or seen.

const statusClr = "\r\x1b[2K"

func TestAttachDrawsStatusFromStatusFile(t *testing.T) {
	r := newRig(t)
	st := &safeBuf{}
	r.opts.status = st
	r.opts.color = true
	r.running(os.Getpid())
	r.status(func(s *turnfile.Status) { s.Step = "Bash: npm test" })
	ch := r.start()
	waitUntil(t, "the tool status", func() bool { return strings.Contains(st.String(), "running Bash…") })
	if !strings.Contains(st.String(), "\x1b[38;5;208m⠋") {
		t.Errorf("first frame is not the foreground's: %q", st.String())
	}
	// the step changes: the wording follows
	r.status(func(s *turnfile.Status) { s.Step = "thinking" })
	waitUntil(t, "thinking", func() bool { return strings.Contains(st.String(), "thinking…") })
	r.say("answer\n")
	r.ended(0)
	if rc := r.wait(ch); rc != 0 {
		t.Fatalf("rc = %d", rc)
	}
	// never in out, never counted in seen
	if got := r.out.String(); got != "answer\n" {
		t.Errorf("out = %q: the status line must stay out of it", got)
	}
	if seen, _ := r.dir.Seen(); seen != int64(len("answer\n")) {
		t.Errorf("seen = %d, want %d", seen, len("answer\n"))
	}
	if !strings.HasSuffix(st.String(), statusClr) {
		t.Errorf("status writer does not end with a clear: %q", st.String())
	}
}

func TestAttachStatusClearedBeforeOutputAndBeforeExit(t *testing.T) {
	r := newRig(t)
	both := &safeBuf{}
	r.opts.out, r.opts.status, r.opts.color = both, both, true
	r.opts.semantic = true
	r.running(os.Getpid())
	r.status(func(s *turnfile.Status) { s.Step = "thinking" })
	ch := r.start()
	waitUntil(t, "status", func() bool { return strings.Contains(both.String(), "thinking…") })
	r.say("hello\n")
	waitUntil(t, "output", func() bool { return strings.Contains(both.String(), "hello\n") })
	if !strings.Contains(both.String(), statusClr+"hello\n") {
		t.Errorf("output not preceded by a clear: %q", both.String())
	}
	waitUntil(t, "raw mode", func() bool { return termios(t, r.slave).Lflag&unix.ISIG == 0 })
	r.type_("\x00") // detach
	if rc := r.wait(ch); rc != attachExitDetached {
		t.Fatalf("rc = %d", rc)
	}
	if !strings.HasSuffix(both.String(), statusClr+"\x1b]133;D;0\a") {
		t.Errorf("detach does not clear before closing the block: %q", both.String())
	}
}

func TestAttachStatusWaitingAndConnecting(t *testing.T) {
	r := newRig(t)
	st := &safeBuf{}
	r.opts.status, r.opts.color = st, true
	// no status of its own yet: connecting
	ch := r.start()
	waitUntil(t, "connecting", func() bool { return strings.Contains(st.String(), "connecting…") })
	r.status(func(s *turnfile.Status) {
		s.PID, s.State, s.Step = os.Getpid(), turnfile.Waiting, "waiting for another tab"
	})
	waitUntil(t, "waiting", func() bool { return strings.Contains(st.String(), "waiting for another tab…") })
	r.ended(0)
	r.wait(ch)
}

func TestAttachNoStatusWhenOff(t *testing.T) {
	r := newRig(t)
	r.running(os.Getpid())
	r.status(func(s *turnfile.Status) { s.Step = "thinking" })
	ch := r.start()
	time.Sleep(200 * time.Millisecond)
	r.ended(0)
	r.wait(ch)
	if r.out.String() != "" {
		t.Errorf("out = %q, want nothing", r.out.String())
	}
}

func TestAttachStatusEnabled(t *testing.T) {
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if !attachStatusEnabled(true, get(nil)) {
		t.Error("off with colour on")
	}
	if attachStatusEnabled(false, get(nil)) {
		t.Error("on without colour")
	}
	if attachStatusEnabled(true, get(map[string]string{"CLI_AGENT_NO_STATUS": "1"})) {
		t.Error("CLI_AGENT_NO_STATUS ignored")
	}
}
