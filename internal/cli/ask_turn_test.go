//go:build !windows

package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// turnArgs are the hidden flags of a turn rendered into dir.
func turnArgs(dir string, more ...string) []string {
	return append([]string{"ask", "--turn-dir", dir, "--width", "100", "--color", "on"}, more...)
}

func readOut(t *testing.T, dir string, color bool) string {
	t.Helper()
	d, err := turnfile.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := d.ReadOut(0, color)
	if err != nil {
		t.Fatal(err)
	}
	return string(c.Data)
}

func statusOf(t *testing.T, dir string) turnfile.Status {
	t.Helper()
	s, err := turnfile.ReadStatus(filepath.Join(dir, "status.json"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return s
}

// waitStatus polls status.json until ok(status).
func waitStatus(t *testing.T, dir, what string, ok func(turnfile.Status) bool) turnfile.Status {
	t.Helper()
	var s turnfile.Status
	eventuallyT(t, what, func() bool { s = statusOf(t, dir); return ok(s) })
	return s
}

// An ask with --turn-dir writes the rendered reply to D/out, not to stdout,
// and ends the status with the exit code.
func TestTurnDirOutputGoesToFile(t *testing.T) {
	a := newAskEnv(t)
	dir := filepath.Join(t.TempDir(), "turn")
	if rc := a.run(turnArgs(dir, "--", "hi")...); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if a.out.Len() != 0 {
		t.Fatalf("stdout got %q", a.out.String())
	}
	// the same bytes a foreground ask prints on a colour terminal (cold-cache
	// note included), minus the live status line
	fg := newAskEnv(t)
	fg.env.ForceTTY = true
	base := fg.env.Getenv
	fg.env.Getenv = func(k string) string {
		if k == "CLI_AGENT_NO_STATUS" {
			return "1"
		}
		return base(k)
	}
	fg.run("ask", "--", "hi")
	if got := readOut(t, dir, true); got != fg.out.String() {
		t.Fatalf("out %q differs from foreground %q", got, fg.out.String())
	}
}

func TestTurnDirColourFollowsFlag(t *testing.T) {
	a := newAskEnv(t)
	t.Setenv("FAKE_FIXTURES", fixDir+"tool_denied.jsonl")
	on, off := filepath.Join(t.TempDir(), "on"), filepath.Join(t.TempDir(), "off")
	a.run(turnArgs(on, "--", "hi")...)
	a.run("ask", "--turn-dir", off, "--width", "100", "--color", "off", "--", "hi")
	if !strings.Contains(readOut(t, on, false), "\x1b[") {
		t.Errorf("--color on: no colour in %q", readOut(t, on, false))
	}
	if got := readOut(t, off, false); strings.Contains(got, "\x1b") || got == "" {
		t.Errorf("--color off: %q", got)
	}
}

// The in-stream status redraws (\r ESC[2K) only make sense on a live
// terminal; a stored output never has them, whatever the environment says.
func TestTurnDirHasNoSpinnerFrames(t *testing.T) {
	const frame = "\r\x1b[2K"
	t.Setenv("FAKE_SLEEP", "400ms") // long enough for the 80ms spinner to redraw

	fg := newAskEnv(t)
	fg.env.ForceTTY = true
	if rc := fg.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if !strings.Contains(fg.out.String(), frame) {
		t.Fatalf("test is vacuous: the foreground ask drew no frames: %q", fg.out.String())
	}

	a := newAskEnv(t)
	a.env.ForceTTY = true
	dir := filepath.Join(t.TempDir(), "turn")
	if rc := a.run(turnArgs(dir, "--", "hi")...); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if got := readOut(t, dir, true); strings.Contains(got, frame) || strings.Contains(got, "connecting") {
		t.Fatalf("out has spinner frames: %q", got)
	}
}

func TestTurnDirModes(t *testing.T) {
	a := newAskEnv(t)
	dir := filepath.Join(t.TempDir(), "turns", "tab")
	if rc := a.run(turnArgs(dir, "--", "hi")...); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	for p, want := range map[string]os.FileMode{
		dir: 0o700, filepath.Join(dir, "out"): 0o600, filepath.Join(dir, "status.json"): 0o600,
	} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", p, fi, err, want)
		}
	}
}

func TestTurnDirStatusEndsWithExitCode(t *testing.T) {
	a := newAskEnv(t)
	dir := filepath.Join(t.TempDir(), "turn")
	before := time.Now().Unix()
	if rc := a.run(turnArgs(dir, "--", "hi")...); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	s := statusOf(t, dir)
	if s.State != turnfile.Ended || s.Exit != 0 || s.PID != os.Getpid() || s.Started < before || s.Step != "" || s.Detached {
		t.Fatalf("%+v", s)
	}

	t.Setenv("FAKE_FIXTURES", "-")
	t.Setenv("FAKE_EXITS", "1")
	dir2 := filepath.Join(t.TempDir(), "turn")
	if rc := a.run(turnArgs(dir2, "--", "hi")...); rc != 1 {
		t.Fatalf("rc=%d", rc)
	}
	if s := statusOf(t, dir2); s.State != turnfile.Ended || s.Exit != 1 {
		t.Fatalf("%+v", s)
	}
}

// Failures before the turn starts are replayable too: stderr goes into out,
// and the status still ends.
func TestTurnDirEarlyFailureEndsStatusAndLandsInOut(t *testing.T) {
	a := newAskEnv(t)
	dir := filepath.Join(t.TempDir(), "turn")
	if rc := a.run(turnArgs(dir, "--backend", "nope", "--", "hi")...); rc != exitUsage {
		t.Fatalf("rc=%d", rc)
	}
	if got := readOut(t, dir, false); !strings.Contains(got, `unknown backend "nope"`) {
		t.Fatalf("out = %q", got)
	}
	if a.err.Len() != 0 {
		t.Fatalf("stderr got %q", a.err.String())
	}
	if s := statusOf(t, dir); s.State != turnfile.Ended || s.Exit != exitUsage {
		t.Fatalf("%+v", s)
	}
}

// While the backend works the status says running and what it does; a tool
// call is "<Tool>: <arg>", cut like the renderer's status.
func TestTurnDirStatusShowsStep(t *testing.T) {
	a := newAskEnv(t)
	a.env.LockTimeout = 0
	fx := filepath.Join(t.TempDir(), "tool.jsonl")
	lines := []string{
		`{"type":"system","subtype":"init","session_id":"` + reportedID + `"}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"Bash"}}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"npm   test"}}]}}`,
	}
	if err := os.WriteFile(fx, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_FIXTURES", fx)
	waitReady, release := holdTurns(t)
	dir := filepath.Join(t.TempDir(), "turn")
	rcc := make(chan int, 1)
	go func() { rcc <- a.run(turnArgs(dir, "--", "hi")...) }()
	waitReady()
	s := waitStatus(t, dir, "the Bash step", func(s turnfile.Status) bool { return s.Step == "Bash: npm test" })
	if s.State != turnfile.Running || s.PID != os.Getpid() {
		t.Fatalf("%+v", s)
	}
	release()
	<-rcc
	if s := statusOf(t, dir); s.State != turnfile.Ended {
		t.Fatalf("%+v", s)
	}
}

// Waiting for the conversation lock another shell holds: state waiting; once
// it is free the turn runs and ends.
func TestTurnDirWaitingOnConversationLock(t *testing.T) {
	a := newAskEnv(t)
	a.env.LockTimeout = 0
	unlock, err := a.store().Lock(context.Background(), a.key(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "turn")
	rcc := make(chan int, 1)
	go func() { rcc <- a.run(turnArgs(dir, "--", "hi")...) }()
	s := waitStatus(t, dir, "state waiting", func(s turnfile.Status) bool { return s.State == turnfile.Waiting })
	if s.Step != "waiting for another tab" || s.PID != os.Getpid() {
		t.Fatalf("%+v", s)
	}
	if a.err.Len() != 0 {
		t.Fatalf("a waiting line went to stderr: %q", a.err.String())
	}
	unlock()
	select {
	case rc := <-rcc:
		if rc != 0 {
			t.Fatalf("rc=%d", rc)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not end")
	}
	if s := statusOf(t, dir); s.State != turnfile.Ended || s.Exit != 0 {
		t.Fatalf("%+v", s)
	}
}

// Waiting in the daemon's queue (the frame `queued`) is state waiting too,
// and the turn is running once it is accepted.
func TestTurnDirWaitingInDaemonQueue(t *testing.T) {
	w := newWarmEnv(t, "slow,t1")
	cl, done := w.runningOutside(t)
	dir := filepath.Join(t.TempDir(), "turn")
	b := w.bg(turnArgs(dir, "--mode", "manual", "--", "second")...)
	w.queuedN(t, cl, 1)
	s := waitStatus(t, dir, "state waiting", func(s turnfile.Status) bool { return s.State == turnfile.Waiting })
	if s.Step != "waiting for another tab" {
		t.Fatalf("%+v", s)
	}
	cl.Interrupt(w.key())
	done()
	if rc := b.wait(t, "queued ask"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, b.err.String())
	}
	if s := statusOf(t, dir); s.State != turnfile.Ended || s.Exit != 0 {
		t.Fatalf("%+v", s)
	}
	if got := readOut(t, dir, false); !strings.Contains(got, "Got it: plum.") {
		t.Fatalf("out = %q", got)
	}
}

// A turn through the warm daemon reports steps too, and its output is not
// written to stdout.
func TestTurnDirWarmRunsAndEnds(t *testing.T) {
	w := newWarmEnv(t, "t1")
	dir := filepath.Join(t.TempDir(), "turn")
	if rc := w.run(turnArgs(dir, "--mode", "manual", "--", "hi")...); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	if w.out.Len() != 0 {
		t.Fatalf("stdout got %q", w.out.String())
	}
	if got := readOut(t, dir, false); !strings.Contains(got, "Got it") {
		t.Fatalf("out = %q", got)
	}
	if s := statusOf(t, dir); s.State != turnfile.Ended || s.Exit != 0 {
		t.Fatalf("%+v", s)
	}
}

func TestTurnFlagsValidation(t *testing.T) {
	a := newAskEnv(t)
	dir := filepath.Join(t.TempDir(), "turn")
	for name, args := range map[string][]string{
		"width without dir":  {"ask", "--width", "80", "--", "hi"},
		"colour without dir": {"ask", "--color", "on", "--", "hi"},
		"zero width":         {"ask", "--turn-dir", dir, "--width", "0", "--", "hi"},
		"bad colour":         {"ask", "--turn-dir", dir, "--color", "maybe", "--", "hi"},
	} {
		if rc := a.run(args...); rc != exitUsage {
			t.Errorf("%s: rc=%d", name, rc)
		}
	}
	if len(a.calls(t)) != 0 {
		t.Error("the backend ran")
	}
	// the flags are internal: the usage text does not offer them
	if strings.Contains(askUsage, "turn-dir") || strings.Contains(askUsage, "--width") {
		t.Error("hidden flags are in the usage text")
	}
}

func TestTurnFlagsRefusedWhereUnsupported(t *testing.T) {
	a := newAskEnv(t)
	old := turnSupported
	turnSupported = false
	t.Cleanup(func() { turnSupported = old })
	dir := filepath.Join(t.TempDir(), "turn")
	if rc := a.run(turnArgs(dir, "--", "hi")...); rc != exitUsage {
		t.Fatalf("rc=%d", rc)
	}
	if !strings.Contains(a.err.String(), "--turn-dir is not supported on this platform") {
		t.Fatalf("err = %q", a.err.String())
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the folder was created")
	}
}
