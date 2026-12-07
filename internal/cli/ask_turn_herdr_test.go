//go:build unix

package cli

import (
	"path/filepath"
	"strconv"
	"testing"
)

// herdr is unchanged in turn mode: working, then idle, also when the turn
// stops because its tab went away.
func TestTurnReportsHerdrWorkingThenIdle(t *testing.T) {
	a := newAskEnv(t)
	log := a.fakeHerdr(t, "")
	dir := filepath.Join(t.TempDir(), "turn")
	if rc := a.run(turnArgs(dir, "--", "hi")...); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if got := herdrStates(t, log); got != "working,idle" {
		t.Fatalf("states = %q", got)
	}

	b := newAskEnv(t)
	log = b.fakeHerdr(t, "")
	ready, _ := hangingBackend(t, b)
	dir = filepath.Join(t.TempDir(), "turn2")
	parent := helperParent(t)
	rc := runBlocked(t, b, turnArgs(dir, "--parent", strconv.Itoa(parent.Process.Pid), "--", "hi"))
	waitForFile(t, ready)
	_ = parent.Process.Kill()
	if got := <-rc; got != exitInterrupted {
		t.Fatalf("rc=%d", got)
	}
	if got := herdrStates(t, log); got != "working,idle" {
		t.Fatalf("states after parent death = %q", got)
	}
}
