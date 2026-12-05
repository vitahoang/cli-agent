//go:build !windows

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Turns of one conversation from several shells: the conversation lock is
// taken before the request is built and held through the whole ask, warm or
// cold (spec §12.2). The daemon's queue is only a safety net.

// bgRun is a command running in the background with its own output and
// interrupt channel (another shell).
type bgRun struct {
	out, err bytes.Buffer
	sigs     chan os.Signal
	rc       chan int
}

func (w *warmEnv) bg(args ...string) *bgRun {
	b := &bgRun{sigs: make(chan os.Signal, 2), rc: make(chan int, 1)}
	env := w.env
	env.Stdout, env.Stderr, env.Signals = &b.out, &b.err, b.sigs
	go func() { b.rc <- NewRoot("dev").Run(args, env) }()
	return b
}

func (b *bgRun) wait(t *testing.T, what string) int {
	t.Helper()
	select {
	case rc := <-b.rc:
		return rc
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not end", what)
	}
	return 0
}

// holdTurns makes "hold" turns wait for release() and returns the ready
// file the fake writes when such a turn reached it.
func holdTurns(t *testing.T) (waitReady func(), release func()) {
	t.Helper()
	dir := t.TempDir()
	ready, rel := filepath.Join(dir, "ready"), filepath.Join(dir, "release")
	t.Setenv("FAKE_READY", ready)
	t.Setenv("FAKE_RELEASE", rel)
	waitReady = func() {
		t.Helper()
		eventuallyT(t, "the held turn to reach claude", func() bool { _, err := os.Stat(ready); return err == nil })
	}
	release = func() { os.WriteFile(rel, []byte("1"), 0o644) }
	return waitReady, release
}

// lockWaits reports each start of a wait for a conversation lock.
func lockWaits(t *testing.T) <-chan struct{} {
	c := make(chan struct{}, 8)
	lockWaitHook = func() { c <- struct{}{} }
	t.Cleanup(func() { lockWaitHook = nil })
	return c
}

func waitSignal(t *testing.T, what string, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func eventuallyT(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A second shell's ask, sent while a new conversation's first turn runs
// (no stored and no pending id), waits for it and then continues the same
// conversation on the same process instead of starting its own.
func TestSecondAskWaitsAndContinuesFirstConversation(t *testing.T) {
	w := newWarmEnv(t, "hold,t2")
	waitReady, release := holdTurns(t)
	waits := lockWaits(t)
	a := w.bg("ask", "--mode", "manual", "--", "one")
	waitReady()
	b := w.bg("ask", "--mode", "manual", "--", "two")
	waitSignal(t, "the second ask to wait for the lock", waits)
	if w.stdinHas(`"two`) {
		t.Fatal("the second ask reached claude while the first ran")
	}
	release()
	if rc := a.wait(t, "first ask"); rc != 0 {
		t.Fatalf("first rc=%d err=%q", rc, a.err.String())
	}
	if rc := b.wait(t, "second ask"); rc != 0 {
		t.Fatalf("second rc=%d err=%q", rc, b.err.String())
	}
	if n := len(w.spawns()); n != 1 {
		t.Fatalf("spawns=%d: the second ask started its own conversation", n)
	}
	if id, _, _ := w.store().Get(w.key()); id != fixSID {
		t.Fatalf("stored %q", id)
	}
}

// /new (reset) while another shell's warm turn runs waits for that turn;
// the conversation then stays reset and the next ask starts a fresh one.
func TestResetWaitsForRunningWarmTurn(t *testing.T) {
	w := newWarmEnv(t, "hold;t1")
	waitReady, release := holdTurns(t)
	waits := lockWaits(t)
	a := w.bg("ask", "--mode", "manual", "--", "one")
	waitReady()
	r := w.bg("reset")
	waitSignal(t, "reset to wait for the lock", waits)
	release()
	if rc := a.wait(t, "ask"); rc != 0 {
		t.Fatalf("ask rc=%d err=%q", rc, a.err.String())
	}
	if rc := r.wait(t, "reset"); rc != 0 {
		t.Fatalf("reset rc=%d err=%q", rc, r.err.String())
	}
	if id, ok, _ := w.store().Get(w.key()); ok {
		t.Fatalf("stored id %q came back after the reset", id)
	}
	if rc := w.run("ask", "--mode", "manual", "--", "fresh"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	sp := w.spawns()
	if len(sp) != 2 || slices.Contains(sp[1].Argv, "--resume") {
		t.Fatalf("spawns %v", sp)
	}
}

// The lock wait has no time limit; Ctrl+C while waiting ends that ask with
// 130 and leaves the running turn alone.
func TestCtrlCWhileWaitingForLock(t *testing.T) {
	w := newWarmEnv(t, "hold,t2")
	waitReady, release := holdTurns(t)
	waits := lockWaits(t)
	a := w.bg("ask", "--mode", "manual", "--", "one")
	waitReady()
	b := w.bg("ask", "--mode", "manual", "--", "two")
	waitSignal(t, "the second ask to wait for the lock", waits)
	time.Sleep(2500 * time.Millisecond) // longer than the old 2 s limit
	select {
	case rc := <-b.rc:
		t.Fatalf("the wait gave up: rc=%d err=%q", rc, b.err.String())
	default:
	}
	b.sigs <- syscall.SIGINT
	if rc := b.wait(t, "second ask"); rc != 130 {
		t.Fatalf("second rc=%d err=%q", rc, b.err.String())
	}
	if w.stdinHas(`"subtype":"interrupt"`) || w.stdinHas(`"two`) {
		t.Fatal("the cancelled ask reached claude")
	}
	release()
	if rc := a.wait(t, "first ask"); rc != 0 || !strings.Contains(a.out.String(), "Got it: plum.") {
		t.Fatalf("first rc=%d out=%q err=%q", rc, a.out.String(), a.err.String())
	}
}

// remember never overwrites an id another client stored meanwhile.
func TestRememberKeepsIDStoredMeanwhile(t *testing.T) {
	w := newWarmEnv(t, "hold")
	waitReady, release := holdTurns(t)
	a := w.bg("ask", "--mode", "manual", "--", "one")
	waitReady()
	const other = "22222222-2222-4222-8222-222222222222"
	if err := w.store().Put(w.key(), other); err != nil {
		t.Fatal(err)
	}
	release()
	if rc := a.wait(t, "ask"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if id, _, _ := w.store().Get(w.key()); id != other {
		t.Fatalf("stored %q, want %q kept", id, other)
	}
}
