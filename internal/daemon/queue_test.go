//go:build !windows

package daemon

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
)

// The per-conversation turn queue (protocol v3), against in-memory sessions.

// bgAsk is an ask running in the background; its channels close when the
// matching hook runs (first: the first event).
type bgAsk struct {
	queued, accepted, first chan struct{}
	out                     chan askResult
	turn                    uint64 // set before accepted closes
}

func (h *memHarness) bg(ctx context.Context, r Request) *bgAsk {
	a := &bgAsk{queued: make(chan struct{}), accepted: make(chan struct{}), first: make(chan struct{}), out: make(chan askResult, 1)}
	go func() {
		var res askResult
		var mu sync.Mutex
		var once sync.Once
		res.end = h.m.ask(ctx, r, askHooks{
			queued:   func() error { close(a.queued); return nil },
			accepted: func(turn uint64) error { a.turn = turn; close(a.accepted); return nil },
			sent:     func() error { res.sent = true; return nil },
		}, func(e event.Event) error {
			mu.Lock()
			res.evs = append(res.evs, e)
			mu.Unlock()
			once.Do(func() { close(a.first) })
			return nil
		})
		a.out <- res
	}()
	return a
}

func waitFor(t *testing.T, what string, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func closed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// running starts an ask and waits until its turn streams.
func (h *memHarness) running(ctx context.Context, prompt string) *bgAsk {
	h.t.Helper()
	a := h.bg(ctx, h.req(prompt))
	waitFor(h.t, prompt+" streaming", a.first)
	if closed(a.queued) {
		h.t.Fatalf("%s: queued although the conversation was idle", prompt)
	}
	return a
}

// queuedAsk starts an ask that must be queued behind a running turn.
func (h *memHarness) queuedAsk(ctx context.Context, r Request) *bgAsk {
	h.t.Helper()
	a := h.bg(ctx, r)
	waitFor(h.t, r.Prompt+" queued", a.queued)
	if closed(a.accepted) {
		h.t.Fatalf("%s: accepted while another turn runs", r.Prompt)
	}
	return a
}

func TestQueueSecondAskWaitsThenRunsOnSameSession(t *testing.T) {
	h := newMem(t, "hold,ok")
	a := h.running(context.Background(), "one")
	b := h.queuedAsk(context.Background(), h.req("two"))
	time.Sleep(50 * time.Millisecond)
	if got := h.b.session(0).entries(); got != "turn:one" {
		t.Fatalf("log %q", got)
	}
	close(h.b.release)
	if res := wait(t, a.out); !res.end.OK {
		t.Fatalf("first %+v", res.end)
	}
	res := wait(t, b.out)
	if !res.end.OK || !res.sent || texts(res.evs) != "hi" || !closed(b.accepted) {
		t.Fatalf("second %+v", res)
	}
	if got := h.b.session(0).entries(); got != "turn:one turn:two" || h.b.spawned() != 1 {
		t.Fatalf("log %q spawned %d", got, h.b.spawned())
	}
	if n := queuedOn(h.m, "k"); n != 0 {
		t.Fatalf("queue %d", n)
	}
}

func TestQueueFIFO(t *testing.T) {
	h := newMem(t, "hold,ok")
	a := h.running(context.Background(), "one")
	var qs []*bgAsk
	for _, p := range []string{"two", "three", "four"} {
		qs = append(qs, h.queuedAsk(context.Background(), h.req(p)))
	}
	if n := queuedOn(h.m, "k"); n != 3 {
		t.Fatalf("queue %d", n)
	}
	if st := h.m.Status(); len(st) != 1 || st[0].Queued != 3 || !st[0].Busy {
		t.Fatalf("status %+v", st)
	}
	close(h.b.release)
	wait(t, a.out)
	for i, q := range qs {
		if res := wait(t, q.out); !res.end.OK {
			t.Fatalf("%d: %+v", i, res.end)
		}
	}
	if got := h.b.session(0).entries(); got != "turn:one turn:two turn:three turn:four" {
		t.Fatalf("log %q", got)
	}
}

// A queued client that goes away (Ctrl+C) leaves the queue; the running turn
// is not interrupted.
func TestQueuedClientGoneLeavesQueue(t *testing.T) {
	h := newMem(t, "hold,ok")
	a := h.running(context.Background(), "one")
	ctx, cancel := context.WithCancel(context.Background())
	b := h.queuedAsk(ctx, h.req("two"))
	cancel()
	res := wait(t, b.out)
	if res.end.OK || res.sent || len(res.evs) != 0 || closed(b.accepted) {
		t.Fatalf("queued %+v", res)
	}
	if n := queuedOn(h.m, "k"); n != 0 {
		t.Fatalf("queue %d", n)
	}
	if got := h.b.session(0).entries(); got != "turn:one" {
		t.Fatalf("running turn touched: %q", got)
	}
	close(h.b.release)
	if res := wait(t, a.out); !res.end.OK {
		t.Fatalf("first %+v", res.end)
	}
	// the conversation is free again: the next ask is not queued
	c := h.bg(context.Background(), h.req("three"))
	if res := wait(t, c.out); !res.end.OK || closed(c.queued) {
		t.Fatalf("third %+v queued %v", res.end, closed(c.queued))
	}
	if got := h.b.session(0).entries(); got != "turn:one turn:three" {
		t.Fatalf("log %q", got)
	}
}

// The running turn's session dies (killed): the queued ask runs on a new one.
func TestQueuedAskRunsOnNewSessionAfterKill(t *testing.T) {
	h := newMem(t, "hold,ok")
	a := h.running(context.Background(), "one")
	b := h.queuedAsk(context.Background(), h.req("two"))
	h.b.session(0).end(&backend.ExitError{Code: -1})
	if res := wait(t, a.out); !strings.HasPrefix(res.end.Reason, ReasonExited) {
		t.Fatalf("first %+v", res.end)
	}
	if res := wait(t, b.out); !res.end.OK || !res.sent {
		t.Fatalf("second %+v", res.end)
	}
	if h.b.spawned() != 2 || h.b.session(1).entries() != "turn:two" {
		t.Fatalf("spawned %d", h.b.spawned())
	}
}

// Another fingerprint queues too; at the front it replaces the idle session.
func TestQueuedOtherFingerprintReplacesWhenIdle(t *testing.T) {
	h := newMem(t, "hold,ok")
	a := h.running(context.Background(), "one")
	r := h.req("two")
	r.Model = "other"
	b := h.queuedAsk(context.Background(), r)
	// warm with another fingerprint leaves a busy conversation alone
	if end := h.m.Warm(r); !end.OK || end.Reason != ReasonBusy || h.b.spawned() != 1 {
		t.Fatalf("warm %+v spawned %d", end, h.b.spawned())
	}
	close(h.b.release)
	wait(t, a.out)
	if res := wait(t, b.out); !res.end.OK {
		t.Fatalf("second %+v", res.end)
	}
	if h.b.spawned() != 2 || h.b.session(1).req.Model != "other" || h.b.session(1).entries() != "turn:two" {
		t.Fatalf("spawned %d", h.b.spawned())
	}
}

// Shutting down ends queued asks with shutting_down (nothing was sent).
func TestQueuedAskOnShutdown(t *testing.T) {
	h := newMem(t, "hold,ok")
	a := h.running(context.Background(), "one")
	b := h.queuedAsk(context.Background(), h.req("two"))
	h.m.shutdown(false)
	h.m.wake()
	if res := wait(t, b.out); res.end.Reason != ReasonShuttingDown || res.sent {
		t.Fatalf("queued %+v", res.end)
	}
	// the running ask ends as its session is stopped; like Serve, wait for
	// the asks before the manager's own goroutines (Close in Cleanup)
	if res := wait(t, a.out); res.end.OK {
		t.Fatalf("running %+v", res.end)
	}
}

// Each queued turn applies its own mode.
func TestQueuedTurnsApplyOwnMode(t *testing.T) {
	h := newMem(t, "hold,ok")
	a := h.running(context.Background(), "one")
	r := h.req("two")
	r.Mode = "plan"
	b := h.queuedAsk(context.Background(), r)
	c := h.queuedAsk(context.Background(), h.req("three"))
	close(h.b.release)
	for _, x := range []*bgAsk{a, b, c} {
		if res := wait(t, x.out); !res.end.OK {
			t.Fatalf("%+v", res.end)
		}
	}
	if got := h.b.session(0).entries(); got != "turn:one mode:plan turn:two mode:manual turn:three" {
		t.Fatalf("log %q", got)
	}
}

// An interrupt naming the previous turn (Ctrl+C that arrives after its turn
// ended) does not reach the queued turn now running; one naming the running
// turn does.
func TestInterruptStaleTurnSparesNextTurn(t *testing.T) {
	h := newMem(t, "hold,slow")
	a := h.running(context.Background(), "one")
	waitFor(t, "one accepted", a.accepted)
	b := h.queuedAsk(context.Background(), h.req("two"))
	close(h.b.release)
	if res := wait(t, a.out); !res.end.OK {
		t.Fatalf("first %+v", res.end)
	}
	waitFor(t, "two streaming", b.first)
	if a.turn == 0 || b.turn == a.turn {
		t.Fatalf("turn ids %d %d", a.turn, b.turn)
	}
	if end := h.m.InterruptTurn("k", a.turn); !end.OK || end.Reason != ReasonNotRunning {
		t.Fatalf("stale interrupt %+v", end)
	}
	if got := h.b.session(0).entries(); strings.Contains(got, "interrupt") {
		t.Fatalf("stale interrupt reached the session: %q", got)
	}
	if end := h.m.InterruptTurn("k", b.turn); !end.OK || end.Reason != "" {
		t.Fatalf("own interrupt %+v", end)
	}
	res := wait(t, b.out)
	if e, ok := last(res.evs).(event.Error); !res.end.OK || !ok || e.Kind != event.ErrInterrupted {
		t.Fatalf("second %+v %#v", res.end, last(res.evs))
	}
}

// queuedOn is the number of asks queued on key (not counting the running one).
func queuedOn(m *Manager, key string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if q := m.queues[key]; q != nil {
		return len(q.waiting)
	}
	return 0
}
