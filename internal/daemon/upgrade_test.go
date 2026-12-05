//go:build !windows

package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/event"
)

// Upgrade by draining in place (spec 2026-12-04 §12.7–9): the old daemon
// keeps its socket, starts no turn, finishes the running ones, then exits.

// memServer is a memHarness served on a socket.
type memServer struct {
	*memHarness
	sock   string
	cl     Client
	served chan error
}

func serveMem(t *testing.T, turns string, opts ...hopt) *memServer {
	t.Helper()
	h := newMem(t, turns, opts...)
	s := &memServer{memHarness: h, sock: filepath.Join(shortDir(t), "d.sock"), served: make(chan error, 1)}
	ln, err := Listen(s.sock)
	if err != nil {
		t.Fatal(err)
	}
	s.cl = Client{Socket: s.sock}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { s.served <- Serve(ctx, ln, h.m); ln.Close() }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-s.served:
			s.served <- err
		case <-time.After(10 * time.Second):
			t.Error("Serve did not return")
		}
	})
	return s
}

// exited reports whether Serve returned within d.
func (s *memServer) exited(d time.Duration) bool {
	select {
	case err := <-s.served:
		s.served <- err
		return true
	case <-time.After(d):
		return false
	}
}

type clientAsk struct {
	queued, accepted, sent, first chan struct{}
	turn                          uint64
	done                          chan struct{}
	end                           End
	err                           error
	evs                           []event.Event
}

// ask runs a client ask in the background.
func (s *memServer) ask(key, prompt string) *clientAsk {
	a := &clientAsk{queued: make(chan struct{}), accepted: make(chan struct{}), sent: make(chan struct{}),
		first: make(chan struct{}), done: make(chan struct{})}
	r := s.req(prompt)
	r.Key = key
	go func() {
		defer close(a.done)
		first := false
		a.end, a.err = s.cl.Ask(context.Background(), r, AskHandler{
			Queued:   func() { close(a.queued) },
			Accepted: func(turn uint64) { a.turn = turn; close(a.accepted) },
			Sent:     func() { close(a.sent) },
			Event: func(e event.Event) {
				a.evs = append(a.evs, e)
				if !first {
					first = true
					close(a.first)
				}
			},
		})
	}()
	return a
}

func (a *clientAsk) wait(t *testing.T) {
	t.Helper()
	waitFor(t, "the ask to end", a.done)
}

func (s *memServer) upgrade(t *testing.T) {
	t.Helper()
	end, err := s.cl.Upgrade()
	if err != nil || !end.OK {
		t.Fatalf("upgrade: %+v %v", end, err)
	}
}

// An upgrade while a turn streams: the turn completes, then the daemon exits.
func TestUpgradeLetsRunningTurnFinishThenExits(t *testing.T) {
	s := serveMem(t, "hold")
	a := s.ask("k", "one")
	waitFor(t, "the turn to stream", a.first)
	s.upgrade(t)
	st, err := s.cl.StatusReply()
	if err != nil || !st.Draining || len(st.Processes) != 1 || !st.Processes[0].Busy {
		t.Fatalf("status while draining: %+v %v", st, err)
	}
	if s.exited(200 * time.Millisecond) {
		t.Fatal("the daemon exited while a turn was running")
	}
	close(s.b.release)
	a.wait(t)
	if a.err != nil || !a.end.OK {
		t.Fatalf("turn: %+v %v", a.end, a.err)
	}
	if _, ok := last(a.evs).(event.Done); !ok {
		t.Fatalf("turn did not complete: %v", a.evs)
	}
	if !s.exited(5 * time.Second) {
		t.Fatal("the daemon did not exit after the drain")
	}
}

// With no turn running the daemon exits at once.
func TestUpgradeIdleExitsAtOnce(t *testing.T) {
	s := serveMem(t, "ok")
	if r := s.m.Warm(s.req("")); !r.OK {
		t.Fatalf("warm %+v", r)
	}
	s.upgrade(t)
	if !s.exited(5 * time.Second) {
		t.Fatal("the daemon did not exit")
	}
	if got := s.b.session(0).entries(); !strings.Contains(got, "close") {
		t.Fatalf("the idle session was not closed: %q", got)
	}
}

// An ask arriving during the drain is queued, never runs in the old daemon,
// and is told to retry (ReasonUpgrading) once the old daemon is done; an
// ask that was already queued behind the running turn (a client without the
// conversation lock) is not started in the old daemon either.
func TestAskDuringDrainWaitsThenIsToldToRetry(t *testing.T) {
	s := serveMem(t, "hold")
	a := s.ask("k", "one")
	waitFor(t, "the turn to stream", a.first)
	before := s.ask("k", "same conversation, queued before")
	waitFor(t, "queued", before.queued)
	s.upgrade(t)
	other := s.ask("k2", "another conversation, during the drain")
	waitFor(t, "queued", other.queued)
	late := s.ask("k", "same conversation, during the drain")
	waitFor(t, "queued", late.queued)
	time.Sleep(50 * time.Millisecond)
	if s.b.spawned() != 1 {
		t.Fatalf("a session started during the drain: %d", s.b.spawned())
	}
	close(s.b.release)
	a.wait(t)
	for _, q := range []*clientAsk{before, other, late} {
		q.wait(t)
		if q.err != nil || q.end.Reason != ReasonUpgrading || closed(q.accepted) || closed(q.sent) {
			t.Fatalf("queued ask: end=%+v err=%v accepted=%v", q.end, q.err, closed(q.accepted))
		}
	}
	if got := s.b.session(0).entries(); strings.Count(got, "turn:") != 1 {
		t.Fatalf("turns in the old daemon: %q", got)
	}
	if !s.exited(5 * time.Second) {
		t.Fatal("the daemon did not exit")
	}
}

// Interrupts (and status) still reach a draining daemon's running turn.
func TestInterruptReachesDrainingTurn(t *testing.T) {
	s := serveMem(t, "slow")
	a := s.ask("k", "one")
	waitFor(t, "accepted", a.accepted)
	waitFor(t, "the turn to stream", a.first)
	s.upgrade(t)
	if end, err := s.cl.InterruptTurn("k", a.turn); err != nil || !end.OK || end.Reason == ReasonNotRunning {
		t.Fatalf("interrupt %+v %v", end, err)
	}
	a.wait(t)
	if a.err != nil || !a.end.OK || !isInterrupted(last(a.evs)) {
		t.Fatalf("end=%+v err=%v evs=%v", a.end, a.err, a.evs)
	}
	if !s.exited(5 * time.Second) {
		t.Fatal("the daemon did not exit")
	}
}

// A drain that outlasts DrainTimeout kills what is left: the turn's client
// sees a lost connection (no End frame), and the daemon exits.
func TestDrainDeadlineKillsRemainingTurns(t *testing.T) {
	s := serveMem(t, "hold", func(o *Options) { o.DrainTimeout = 200 * time.Millisecond })
	a := s.ask("k", "one")
	waitFor(t, "the turn to stream", a.first)
	start := time.Now()
	s.upgrade(t)
	if !s.exited(5 * time.Second) {
		t.Fatal("the daemon did not exit at the drain deadline")
	}
	if d := time.Since(start); d < 200*time.Millisecond {
		t.Fatalf("exited after %v, before the deadline", d)
	}
	a.wait(t)
	if !errors.Is(a.err, ErrConnection) {
		t.Fatalf("the turn's client: end=%+v err=%v", a.end, a.err)
	}
	if got := s.b.session(0).entries(); !strings.Contains(got, "kill") {
		t.Fatalf("the turn was not killed: %q", got)
	}
}

// warm during the drain starts nothing.
func TestWarmDuringDrain(t *testing.T) {
	s := serveMem(t, "hold")
	a := s.ask("k", "one")
	waitFor(t, "the turn to stream", a.first)
	s.upgrade(t)
	r := s.req("")
	r.Key = "k2"
	if end, err := s.cl.Warm(context.Background(), r); err != nil || end.Reason != ReasonUpgrading {
		t.Fatalf("warm %+v %v", end, err)
	}
	if s.b.spawned() != 1 {
		t.Fatalf("spawned %d", s.b.spawned())
	}
	close(s.b.release)
	a.wait(t)
}

// upgrade is the one op accepted whatever the request's version.
func TestUpgradeAcceptedWhateverVersion(t *testing.T) {
	s := serveMem(t, "ok")
	end, err := s.cl.simple(context.Background(), Request{V: Version + 7, Op: OpStatus}, nil)
	if err != nil || end.Reason != ReasonVersion {
		t.Fatalf("status v+7: %+v %v", end, err)
	}
	end, err = s.cl.simple(context.Background(), Request{V: 2, Op: OpUpgrade}, nil)
	if err != nil || !end.OK {
		t.Fatalf("upgrade v2: %+v %v", end, err)
	}
	if !s.exited(5 * time.Second) {
		t.Fatal("the daemon did not exit")
	}
}

// status reports the daemon's build.
func TestStatusReportsBuild(t *testing.T) {
	b := Build{Version: "1.2.3", Exe: "/opt/cli-agent", ModTime: time.Unix(1700000000, 5).UTC(), PID: 42}
	s := serveMem(t, "ok", func(o *Options) { o.Build = b })
	p, err := s.cl.Probe()
	if err != nil || p.Version != Version || p.Build != b || p.Draining {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestNeedsUpgrade(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	t1 := t0.Add(time.Minute)
	rel := func(v, exe string, mt time.Time) Build { return Build{Version: v, Exe: exe, ModTime: mt} }
	for _, c := range []struct {
		name  string
		me, d Build
		want  bool
	}{
		{"same build", rel("1.0", "/a", t0), rel("1.0", "/a", t0), false},
		{"the daemon cannot tell its executable", rel("1.0", "/a", t1), Build{Version: "0.9", PID: 7}, false},
		{"we cannot tell who we are", Build{}, rel("1.0", "/a", t0), false},
		{"rebuilt in place (dev)", rel("dev", "/a", t1), rel("dev", "/a", t0), true},
		{"rebuilt in place, new version", rel("1.1", "/a", t1), rel("1.0", "/a", t0), true},
		{"the daemon is the newer file at our path", rel("1.0", "/a", t0), rel("1.1", "/a", t1), false},
		{"same file time, other version", rel("1.1", "/a", t0), rel("1.0", "/a", t0), true},
		{"dev build at another path", rel("dev", "/b", t1), rel("dev", "/a", t0), false},
		{"dev build vs a release elsewhere", rel("dev", "/b", t1), rel("1.0", "/a", t0), false},
		{"release elsewhere, ours newer", rel("1.1", "/b", t0), rel("1.0", "/a", t1), true},
		{"release elsewhere, ours older (no ping-pong)", rel("1.0", "/b", t1), rel("1.1", "/a", t0), false},
		{"release elsewhere, same version", rel("1.0", "/b", t1), rel("1.0", "/a", t0), false},
		{"release elsewhere, numeric order", rel("v1.10.0", "/b", t0), rel("1.2.0", "/a", t0), true},
		{"release elsewhere, numeric order reversed", rel("1.2.0", "/b", t0), rel("v1.10.0", "/a", t0), false},
		{"release elsewhere, ours the release of their rc", rel("1.1.0", "/b", t0), rel("1.1.0-rc1", "/a", t0), true},
		{"release elsewhere, ours an rc of their release", rel("1.1.0-rc1", "/b", t0), rel("1.1.0", "/a", t0), false},
		{"release elsewhere, ours a newer rc", rel("1.1.0-rc2", "/b", t0), rel("1.1.0-rc1", "/a", t0), true},
		{"release elsewhere, daemon a dev build", rel("1.0", "/b", t0), rel("dev", "/a", t0), false},
		{"release elsewhere, unparsable", rel("nightly", "/b", t1), rel("1.0", "/a", t0), false},
	} {
		if got := NeedsUpgrade(c.me, c.d); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

// A daemon reporting no build predates the upgrade op: it is older. One
// that reports a build but could not tell its executable is not replaced
// on every command.
func TestProbeStale(t *testing.T) {
	me := Build{Version: "1.0", Exe: "/a", ModTime: time.Unix(1700000000, 0)}
	r, err := probeWith(t, `{"status":{"processes":[]}}`+"\n"+`{"end":{"ok":true}}`)
	if err != nil || !r.Stale(me) {
		t.Fatalf("no build: %+v %v", r, err)
	}
	r, err = probeWith(t, `{"status":{"processes":[],"build":{"version":"0.9","exe":"","mtime":"0001-01-01T00:00:00Z","pid":7}}}`+"\n"+`{"end":{"ok":true}}`)
	if err != nil || r.Stale(me) {
		t.Fatalf("build without exe: %+v %v", r, err)
	}
}

// An upgrade that lands after an ask took its conversation's turn but
// before the turn started: the ask starts nothing (no session either) and
// is held like any other (with a queued frame), then told to retry.
func TestUpgradeAfterTakeTurnStartsNothing(t *testing.T) {
	s := serveMem(t, "ok")
	s.m.afterTakeTurn = func() { s.m.Upgrade() }
	a := s.ask("k", "one")
	a.wait(t)
	if a.err != nil || a.end.Reason != ReasonUpgrading || closed(a.accepted) || s.b.spawned() != 0 {
		t.Fatalf("end=%+v err=%v accepted=%v spawned=%d", a.end, a.err, closed(a.accepted), s.b.spawned())
	}
	if !closed(a.queued) {
		t.Fatal("held without a queued frame: the client would take the daemon for wedged")
	}
	if !s.exited(5 * time.Second) {
		t.Fatal("the daemon did not exit")
	}
}

// A daemon finishing its drain has closed its socket but still holds the
// daemon lock while its processes stop: Ensure keeps polling (up to
// RestartWait) instead of giving up after its usual wait.
func TestEnsureWaitsWhileDaemonLockHeld(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "daemon.sock")
	lock, err := os.OpenFile(filepath.Join(dir, LockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	served := make(chan net.Listener, 1)
	t.Cleanup(func() {
		select {
		case ln := <-served:
			ln.Close()
		case <-time.After(3 * time.Second):
		}
	})
	spawn := func() error {
		go func() { // the successor listens once the old daemon lets go
			time.Sleep(1500 * time.Millisecond)
			lock.Close()
			// the real hand-over has a gap: the old daemon has let go, the
			// successor has not taken the lock or listened yet
			time.Sleep(300 * time.Millisecond)
			ln, err := Listen(sock)
			if err != nil {
				return
			}
			served <- ln
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
		return nil
	}
	if err := EnsureWithin(context.Background(), sock, spawn, time.Second); err != nil {
		t.Fatalf("Ensure gave up while the old daemon was stopping: %v", err)
	}
}
