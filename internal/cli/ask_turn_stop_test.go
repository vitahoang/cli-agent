//go:build unix

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// helperParent starts a process that stands in for the tab's shell. It is
// reaped as soon as it dies (a zombie would still look alive to kill(pid, 0)).
func helperParent(t *testing.T) *exec.Cmd {
	t.Helper()
	sleep := "/bin/sleep" // newAskEnv narrows PATH, so no lookup
	if !exists(sleep) {
		sleep = "/usr/bin/sleep"
	}
	cmd := exec.Command(sleep, "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	eventuallyT(t, path, func() bool { _, err := os.Stat(path); return err == nil })
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// runBlocked runs a turn whose backend hangs and returns when it ended.
func runBlocked(t *testing.T, a *askEnv, args []string) chan int {
	t.Helper()
	rc := make(chan int, 1)
	go func() { rc <- a.run(args...) }()
	return rc
}

func hangingBackend(t *testing.T, a *askEnv) (ready, pid string) {
	t.Helper()
	ready, pid = a.fakeFiles(t)
	t.Setenv("FAKE_FIXTURES", "-")
	t.Setenv("FAKE_SLEEP", "30s")
	return
}

func checkStoppedTurn(t *testing.T, dir string, rc chan int, started time.Time, pid string) {
	t.Helper()
	select {
	case got := <-rc:
		if got != exitInterrupted {
			t.Fatalf("rc=%d, want 130", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the turn did not stop within 3s")
	}
	if d := time.Since(started); d > 3*time.Second {
		t.Fatalf("took %v", d)
	}
	if !gone(t, pid) {
		t.Fatal("the backend did not see the interrupt")
	}
	if exists(filepath.Join(dir, "out")) || exists(filepath.Join(dir, "seen")) {
		t.Fatal("out/seen not deleted")
	}
	if s := statusOf(t, dir); s.State != turnfile.Ended || s.Exit != exitInterrupted {
		t.Fatalf("status %+v, want ended with 130", s)
	}
}

// The tab's shell dies: the turn notices within about a second, interrupts
// the backend as on Ctrl+C, and removes its output (nobody is left to read it).
func TestTurnParentDeathInterruptsAndDeletesOut(t *testing.T) {
	a := newAskEnv(t)
	ready, pid := hangingBackend(t, a)
	dir := filepath.Join(t.TempDir(), "turn")
	parent := helperParent(t)
	rc := runBlocked(t, a, turnArgs(dir, "--parent", strconv.Itoa(parent.Process.Pid), "--", "hi"))
	waitForFile(t, ready)
	// a seen file from an earlier watch goes too
	if err := os.WriteFile(filepath.Join(dir, "seen"), []byte("0 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = parent.Process.Kill()
	checkStoppedTurn(t, dir, rc, time.Now(), pid)
}

// A backend that ignores the interrupt is given up on after the abandon
// window, as on a second Ctrl+C.
func TestTurnParentDeathAbandonsAfterTheWindow(t *testing.T) {
	a := newAskEnv(t)
	ready, pid := hangingBackend(t, a)
	t.Setenv("FAKE_IGNORE_INT", "1")
	dir := filepath.Join(t.TempDir(), "turn")
	parent := helperParent(t)
	rc := runBlocked(t, a, turnArgs(dir, "--parent", strconv.Itoa(parent.Process.Pid), "--", "hi"))
	waitForFile(t, ready)
	start := time.Now()
	_ = parent.Process.Kill()
	select {
	case got := <-rc:
		if got != exitInterrupted {
			t.Fatalf("rc=%d", got)
		}
	case <-time.After(2*time.Second + abandonWait + 2*time.Second):
		t.Fatal("never gave up")
	}
	if d := time.Since(start); d < abandonWait-300*time.Millisecond {
		t.Fatalf("gave up after %v, before the abandon window", d)
	}
	if !gone(t, pid) || exists(filepath.Join(dir, "out")) {
		t.Fatal("backend alive or out left")
	}
}

// A parent that is already gone when the turn starts stops it too.
func TestTurnParentAlreadyGone(t *testing.T) {
	a := newAskEnv(t)
	_, pid := hangingBackend(t, a)
	dir := filepath.Join(t.TempDir(), "turn")
	parent := helperParent(t)
	_ = parent.Process.Kill()
	time.Sleep(200 * time.Millisecond)
	rc := runBlocked(t, a, turnArgs(dir, "--parent", strconv.Itoa(parent.Process.Pid), "--", "hi"))
	select {
	case got := <-rc:
		if got != exitInterrupted {
			t.Fatalf("rc=%d", got)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("did not stop")
	}
	_ = pid
	if exists(filepath.Join(dir, "out")) {
		t.Fatal("out left")
	}
}

// SIGTERM and SIGHUP to the turn process do the same, without a parent flag.
func TestTurnSignalsStopAndDeleteOut(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			a := newAskEnv(t)
			ready, pid := hangingBackend(t, a)
			dir := filepath.Join(t.TempDir(), "turn")
			rc := runBlocked(t, a, turnArgs(dir, "--", "hi"))
			waitForFile(t, ready)
			start := time.Now()
			if err := syscall.Kill(os.Getpid(), sig); err != nil {
				t.Fatal(err)
			}
			checkStoppedTurn(t, dir, rc, start, pid)
		})
	}
}

// Ctrl+C forwarded by attach (SIGINT) is an interrupt only: the output stays.
func TestTurnSigintKeepsOut(t *testing.T) {
	a := newAskEnv(t)
	ready, _ := hangingBackend(t, a)
	dir := filepath.Join(t.TempDir(), "turn")
	rc := runBlocked(t, a, turnArgs(dir, "--", "hi"))
	waitForFile(t, ready)
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if got := <-rc; got != exitInterrupted {
		t.Fatalf("rc=%d", got)
	}
	if !exists(filepath.Join(dir, "out")) {
		t.Fatal("out deleted by a plain Ctrl+C")
	}
}

func TestTurnParentTTYFlagsNeedTurnDir(t *testing.T) {
	for _, args := range [][]string{
		{"ask", "--parent", "5", "--", "hi"},
		{"ask", "--tty", "/dev/null", "--", "hi"},
		{"ask", "--turn-dir", filepath.Join(t.TempDir(), "d"), "--parent", "0", "--", "hi"},
		{"ask", "--turn-dir", filepath.Join(t.TempDir(), "d"), "--parent", "abc", "--", "hi"},
	} {
		a := newAskEnv(t)
		if rc := a.run(args...); rc != exitUsage {
			t.Errorf("%v: rc=%d err=%q", args, rc, a.err.String())
		}
	}
}

const (
	oscReady   = "\x1b]9;cli-agent: reply ready\a"
	oscStopped = "\x1b]9;cli-agent: agent stopped\a"
)

// Notification on the end of a turn: setting × known terminal × detached ×
// outcome. The status is flipped to detached when the turn ends, as attach
// would have done at any time before.
func TestTurnNotifyMatrix(t *testing.T) {
	type env map[string]string
	cases := []struct {
		name     string
		setting  string // render.notify; "" leaves the default
		env      env
		detached bool
		fail     bool
		want     string
	}{
		{"on detached ok", "on", nil, true, false, oscReady},
		{"on detached error", "on", nil, true, true, oscStopped},
		{"on attached ok", "on", nil, false, false, ""},
		{"on attached error", "on", nil, false, true, ""},
		{"off detached ok", "off", env{"TERM_PROGRAM": "ghostty"}, true, false, ""},
		{"off detached error", "off", env{"TERM_PROGRAM": "ghostty"}, true, true, ""},
		{"auto ghostty ok", "auto", env{"TERM_PROGRAM": "ghostty"}, true, false, oscReady},
		{"auto ghostty error", "auto", env{"TERM_PROGRAM": "ghostty"}, true, true, oscStopped},
		{"auto ghostty attached", "auto", env{"TERM_PROGRAM": "ghostty"}, false, false, ""},
		{"default is auto: known", "", env{"KITTY_WINDOW_ID": "3"}, true, false, oscReady},
		{"default is auto: unknown", "", env{"TERM_PROGRAM": "Apple_Terminal", "TERM": "xterm-256color"}, true, false, ""},
		{"auto unknown error", "auto", nil, true, true, ""},
		{"auto GHOSTTY_RESOURCES_DIR", "auto", env{"GHOSTTY_RESOURCES_DIR": "/x"}, true, false, oscReady},
		{"auto iTerm", "auto", env{"TERM_PROGRAM": "iTerm.app"}, true, false, oscReady},
		{"auto WezTerm program", "auto", env{"TERM_PROGRAM": "WezTerm"}, true, false, oscReady},
		{"auto WEZTERM_PANE", "auto", env{"WEZTERM_PANE": "1"}, true, false, oscReady},
		{"auto vscode", "auto", env{"TERM_PROGRAM": "vscode"}, true, false, oscReady},
		{"auto TERM=xterm-kitty", "auto", env{"TERM": "xterm-kitty"}, true, false, oscReady},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newAskEnv(t)
			a.env.Getenv = withEnv(a.env.Getenv, c.env)
			if c.setting != "" {
				if err := os.WriteFile(a.cfg, []byte("[render]\nnotify = \""+c.setting+"\"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if c.fail {
				t.Setenv("FAKE_FIXTURES", "-")
				t.Setenv("FAKE_EXITS", "1")
			}
			dir := filepath.Join(t.TempDir(), "turn")
			detachAtEnd(t, dir, c.detached)
			tty := filepath.Join(t.TempDir(), "tty")
			if err := os.WriteFile(tty, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			rc := a.run(turnArgs(dir, "--tty", tty, "--", "hi")...)
			if (rc != 0) != c.fail {
				t.Fatalf("rc=%d", rc)
			}
			got, _ := os.ReadFile(tty)
			if string(got) != c.want {
				t.Fatalf("tty got %q, want %q", got, c.want)
			}
		})
	}
}

// withEnv overlays vars on getenv, hiding the terminal markers of the machine
// the tests run on.
func withEnv(base func(string) string, vars map[string]string) func(string) string {
	hidden := []string{"GHOSTTY_RESOURCES_DIR", "TERM_PROGRAM", "KITTY_WINDOW_ID", "WEZTERM_PANE", "TERM"}
	return func(k string) string {
		if v, ok := vars[k]; ok {
			return v
		}
		for _, h := range hidden {
			if k == h {
				return ""
			}
		}
		return base(k)
	}
}

// detachAtEnd makes the turn's status detached when it ends (what attach does
// at some point before), or leaves it attached.
func detachAtEnd(t *testing.T, dir string, detached bool) {
	t.Helper()
	if !detached {
		return
	}
	turnEndHook = func() {
		d, err := turnfile.Open(dir)
		if err == nil {
			err = attachDetach(d)
		}
		if err != nil {
			t.Errorf("detach: %v", err)
		}
	}
	t.Cleanup(func() { turnEndHook = nil })
}

// attachDetach is what attach does: set detached in one update, only while
// the turn has not ended.
func attachDetach(d *turnfile.Dir) error {
	_, err := d.Update(func(s *turnfile.Status) {
		if s.State != turnfile.Ended {
			s.Detached = true
		}
	})
	return err
}

// The end of the turn and a concurrent attach interleave: whatever the order,
// either end saw detached (it notifies) or detached stays false.
func TestTurnEndAndDetachInterleave(t *testing.T) {
	for i := 0; i < 200; i++ {
		d, err := turnfile.Open(filepath.Join(t.TempDir(), "turn"))
		if err != nil {
			t.Fatal(err)
		}
		ts := newTurnStatus(d, os.Getpid(), int64(i+1), time.Now())
		start := make(chan struct{})
		done := make(chan error, 1)
		go func() { <-start; done <- attachDetach(d) }()
		close(start)
		notify := ts.end(0)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		s, err := d.Status()
		if err != nil {
			t.Fatal(err)
		}
		if s.State != turnfile.Ended || s.Detached != notify {
			t.Fatalf("iteration %d: end said detached=%v but status is %+v", i, notify, s)
		}
	}
}

// No notification without a usable --tty, and none when the tty is a path
// that cannot be opened.
func TestTurnNotifyNeedsATTY(t *testing.T) {
	for name, tty := range map[string]string{"empty": "", "missing": "/nonexistent/dir/tty"} {
		t.Run(name, func(t *testing.T) {
			a := newAskEnv(t)
			if err := os.WriteFile(a.cfg, []byte("[render]\nnotify = \"on\"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(t.TempDir(), "turn")
			detachAtEnd(t, dir, true)
			args := turnArgs(dir, "--tty", tty, "--", "hi")
			if rc := a.run(args...); rc != 0 {
				t.Fatalf("rc=%d err=%q", rc, a.err.String())
			}
			if strings.Contains(a.err.String(), "\x1b]9") || a.out.Len() != 0 {
				t.Fatalf("notification leaked: %q %q", a.out.String(), a.err.String())
			}
		})
	}
}

// A turn stopped because its tab went away never notifies, even when detached
// and the setting is "on": nobody is there.
func TestTurnNoNotifyAfterParentDeath(t *testing.T) {
	a := newAskEnv(t)
	ready, pid := hangingBackend(t, a)
	if err := os.WriteFile(a.cfg, []byte("[render]\nnotify = \"on\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "turn")
	detachAtEnd(t, dir, true)
	tty := filepath.Join(t.TempDir(), "tty")
	if err := os.WriteFile(tty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	parent := helperParent(t)
	rc := runBlocked(t, a, turnArgs(dir, "--tty", tty, "--parent", strconv.Itoa(parent.Process.Pid), "--", "hi"))
	waitForFile(t, ready)
	_ = parent.Process.Kill()
	checkStoppedTurn(t, dir, rc, time.Now(), pid)
	if got, _ := os.ReadFile(tty); len(got) != 0 {
		t.Fatalf("notified after the parent died: %q", got)
	}
}
