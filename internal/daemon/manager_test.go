//go:build !windows

package daemon

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
)

// The Manager against in-memory sessions: no processes, no socket.

const memSID = "11111111-1111-4111-8111-111111111111"

// memBackend is a warm backend whose sessions live in memory. turns lists
// the per-turn behaviours of all its sessions in order (the last repeats):
//
//	ok      Session, Text "hi", Done
//	slow    Text, then Error(interrupted) on Interrupt
//	ignore  Text, then waits for the turn's ctx to be cancelled (no terminal)
//	die     Text, then the session dies with status 3 and stderr "boom"
//	unknown Error(unknown session)
//	hold    Text, then Session and Done once release is closed
//
// setMode: "" confirms, "refuse" refuses, "silent" waits for ctx.
type memBackend struct {
	backend.Backend // nil: only the methods below are used

	mu       sync.Mutex
	turns    []string
	n        int
	setMode  string
	warmErr  error
	sessions []*memSession
	release  chan struct{} // ends "hold" turns
}

func (*memBackend) Name() string { return "mem" }
func (*memBackend) Modes() []backend.Mode {
	return []backend.Mode{{Name: "manual"}, {Name: "plan"}, {Name: "bypassPermissions", Dangerous: true}}
}
func (*memBackend) ValidSessionID(id string) bool {
	return strings.HasPrefix(id, "1111") || strings.HasPrefix(id, "2222")
}

func (b *memBackend) Warm(_ context.Context, req backend.WarmRequest) (backend.WarmSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.warmErr != nil {
		return nil, b.warmErr
	}
	s := &memSession{b: b, req: req, pid: 100 + len(b.sessions), done: make(chan struct{}), intr: make(chan struct{}, 8)}
	b.sessions = append(b.sessions, s)
	return s, nil
}

func (b *memBackend) next() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	k := b.turns[min(b.n, len(b.turns)-1)]
	b.n++
	return k
}

func (b *memBackend) session(i int) *memSession {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sessions[i]
}

func (b *memBackend) spawned() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.sessions)
}

type memSession struct {
	b    *memBackend
	req  backend.WarmRequest
	pid  int
	intr chan struct{}

	mu       sync.Mutex
	log      []string // "turn:<prompt>", "mode:<m>", "interrupt", "close"
	exit     error
	done     chan struct{}
	doneOnce sync.Once
}

func (s *memSession) record(l string) {
	s.mu.Lock()
	s.log = append(s.log, l)
	s.mu.Unlock()
}

func (s *memSession) entries() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.log, " ")
}

func (s *memSession) end(exit error) {
	s.doneOnce.Do(func() {
		s.mu.Lock()
		s.exit = exit
		s.mu.Unlock()
		close(s.done)
	})
}

func (s *memSession) Turn(ctx context.Context, req backend.TurnRequest) (<-chan event.Event, error) {
	select {
	case <-s.done:
		return nil, errors.New("session ended")
	default:
	}
	s.record("turn:" + req.Prompt)
	kind := s.b.next()
	ch := make(chan event.Event)
	go func() {
		defer close(ch)
		switch kind {
		case "ok":
			ch <- event.Session{ID: "22222222-reported"}
			ch <- event.Text{S: "hi"}
			ch <- event.Done{}
		case "unknown":
			ch <- event.Error{Msg: "No conversation found with session ID", Kind: event.ErrUnknownSession}
		case "slow":
			ch <- event.Text{S: "..."}
			select {
			case <-s.intr:
				ch <- event.Error{Msg: "interrupted", Kind: event.ErrInterrupted}
			case <-ctx.Done():
				s.end(&backend.ExitError{Code: -1})
			case <-s.done:
			}
		case "ignore":
			ch <- event.Text{S: "..."}
			select {
			case <-ctx.Done():
				s.end(&backend.ExitError{Code: -1})
			case <-s.done:
			}
		case "hold":
			ch <- event.Text{S: "..."}
			select {
			case <-s.b.release:
				ch <- event.Session{ID: "22222222-reported"}
				ch <- event.Done{}
			case <-s.done:
			}
		case "die":
			ch <- event.Text{S: "..."}
			s.end(&backend.ExitError{Code: 3, Stderr: "boom"})
		}
	}()
	return ch, nil
}

func (s *memSession) SetMode(ctx context.Context, mode string) error {
	s.record("mode:" + mode)
	switch s.b.setMode {
	case "refuse":
		s.end(&backend.ExitError{Code: -1})
		return errors.New("backend refused: no")
	case "silent":
		select {
		case <-ctx.Done():
			s.end(&backend.ExitError{Code: -1})
			return ctx.Err()
		case <-s.done:
			return errors.New("backend exited")
		}
	}
	return nil
}

func (s *memSession) Kill() {
	s.record("kill")
	s.end(&backend.ExitError{Code: -1})
}

func (s *memSession) Interrupt() error {
	s.record("interrupt")
	select {
	case s.intr <- struct{}{}:
	default:
	}
	return nil
}

func (s *memSession) Close() error {
	s.record("close")
	s.end(nil)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exit
}

func (s *memSession) SessionID() string     { return s.req.SessionID }
func (s *memSession) PID() int              { return s.pid }
func (s *memSession) Done() <-chan struct{} { return s.done }

type memHarness struct {
	t *testing.T
	b *memBackend
	m *Manager
}

func newMem(t *testing.T, turns string, opts ...hopt) *memHarness {
	t.Helper()
	b := &memBackend{turns: strings.Split(turns, ","), release: make(chan struct{})}
	o := Options{InterruptTimeout: 2 * time.Second, Backends: func(name string) (backend.Backend, bool) {
		if name == "mem" {
			return b, true
		}
		return backend.Get(name)
	}}
	for _, f := range opts {
		f(&o)
	}
	m := NewManager(o)
	t.Cleanup(m.Close)
	return &memHarness{t: t, b: b, m: m}
}

func (h *memHarness) req(prompt string) Request {
	return Request{V: Version, Op: OpAsk, Key: "k", Backend: "mem", Mode: "manual", SessionID: memSID, Cwd: "/", Prompt: prompt}
}

type askResult struct {
	evs  []event.Event
	end  End
	sent bool
}

func (h *memHarness) ask(ctx context.Context, r Request) askResult {
	var res askResult
	var mu sync.Mutex
	res.end = h.m.ask(ctx, r, askHooks{sent: func() error { res.sent = true; return nil }}, func(e event.Event) error {
		mu.Lock()
		res.evs = append(res.evs, e)
		mu.Unlock()
		return nil
	})
	return res
}

// started runs an ask in the background and waits for its first event.
func (h *memHarness) started(ctx context.Context, r Request) <-chan askResult {
	h.t.Helper()
	first := make(chan struct{})
	out := make(chan askResult, 1)
	go func() {
		var res askResult
		var once sync.Once
		res.end = h.m.ask(ctx, r, askHooks{}, func(e event.Event) error {
			res.evs = append(res.evs, e)
			once.Do(func() { close(first) })
			return nil
		})
		out <- res
	}()
	select {
	case <-first:
	case <-time.After(5 * time.Second):
		h.t.Fatal("turn did not start")
	}
	return out
}

func wait(t *testing.T, c <-chan askResult) askResult {
	t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("ask did not end")
	}
	return askResult{}
}

func TestMemReusesSessionAndTracksID(t *testing.T) {
	h := newMem(t, "ok")
	res := h.ask(context.Background(), h.req("one"))
	if !res.end.OK || res.end.SessionID != "22222222-reported" || !res.sent || texts(res.evs) != "hi" {
		t.Fatalf("%+v", res)
	}
	r := h.req("two")
	r.SessionID, r.Resume = "22222222-reported", true // the reported id keeps the session
	if res := h.ask(context.Background(), r); !res.end.OK || h.b.spawned() != 1 {
		t.Fatalf("%+v spawned %d", res.end, h.b.spawned())
	}
	s := h.b.session(0)
	if s.entries() != "turn:one turn:two" || s.req.Mode != "manual" || s.req.Cwd != "/" || s.req.SessionID != memSID {
		t.Fatalf("log %q req %+v", s.entries(), s.req)
	}
	st := h.m.Status()
	if len(st) != 1 || st[0].PID != 100 || st[0].SessionID != "22222222-reported" || st[0].Busy {
		t.Fatalf("status %+v", st)
	}
}

func TestMemValidation(t *testing.T) {
	h := newMem(t, "ok")
	for name, mut := range map[string]func(*Request){
		"session id": func(r *Request) { r.SessionID = "33333333-3333-4333-8333-333333333333" },
		"mode":       func(r *Request) { r.Mode = "yolo" },
		"dash mode":  func(r *Request) { r.Mode = "-x" },
		"model":      func(r *Request) { r.Model = "-x" },
		"cwd":        func(r *Request) { r.Cwd = "rel" },
		"backend":    func(r *Request) { r.Backend = "nope" },
	} {
		r := h.req("x")
		mut(&r)
		if end := h.m.Warm(r); !strings.HasPrefix(end.Reason, ReasonBadRequest) {
			t.Errorf("%s: %+v", name, end)
		}
	}
	if h.b.spawned() != 0 {
		t.Fatal("spawned on a bad request")
	}
	h.b.warmErr = errors.New("no binary")
	if end := h.m.Warm(h.req("x")); end.Reason != ReasonSpawn+": no binary" {
		t.Fatalf("%+v", end)
	}
}

func TestMemInterrupt(t *testing.T) {
	h := newMem(t, "slow,ok")
	c := h.started(context.Background(), h.req("long"))
	if end := h.m.Interrupt("k"); !end.OK {
		t.Fatalf("%+v", end)
	}
	res := wait(t, c)
	if e, ok := last(res.evs).(event.Error); !res.end.OK || !ok || e.Kind != event.ErrInterrupted {
		t.Fatalf("%+v %#v", res.end, last(res.evs))
	}
	if res := h.ask(context.Background(), h.req("again")); !res.end.OK || h.b.spawned() != 1 {
		t.Fatalf("%+v spawned %d", res.end, h.b.spawned())
	}
}

// A client that goes away interrupts its turn; the session stays.
func TestMemClientGoneInterrupts(t *testing.T) {
	h := newMem(t, "slow,ok")
	ctx, cancel := context.WithCancel(context.Background())
	c := h.started(ctx, h.req("long"))
	cancel()
	if res := wait(t, c); !res.end.OK {
		t.Fatalf("%+v", res.end)
	}
	if !strings.Contains(h.b.session(0).entries(), "interrupt") {
		t.Fatal("no interrupt")
	}
	if st := h.m.Status(); len(st) != 1 || st[0].Busy {
		t.Fatalf("status %+v", st)
	}
}

// An ignored interrupt abandons the turn after InterruptTimeout.
func TestMemInterruptIgnoredKills(t *testing.T) {
	h := newMem(t, "ignore,ok", func(o *Options) { o.InterruptTimeout = 100 * time.Millisecond })
	c := h.started(context.Background(), h.req("long"))
	h.m.Interrupt("k")
	if res := wait(t, c); res.end.Reason != ReasonKilled {
		t.Fatalf("%+v", res.end)
	}
	if st := h.m.Status(); len(st) != 0 {
		t.Fatalf("status %+v", st)
	}
	if res := h.ask(context.Background(), h.req("again")); !res.end.OK || h.b.spawned() != 2 {
		t.Fatalf("%+v spawned %d", res.end, h.b.spawned())
	}
}

func TestMemDiesMidTurn(t *testing.T) {
	h := newMem(t, "die,ok")
	res := h.ask(context.Background(), h.req("x"))
	if res.end.Reason != ReasonExited+" with status 3: boom" {
		t.Fatalf("%+v", res.end)
	}
	if st := h.m.Status(); len(st) != 0 {
		t.Fatalf("status %+v", st)
	}
	if res := h.ask(context.Background(), h.req("again")); !res.end.OK || h.b.spawned() != 2 {
		t.Fatalf("%+v spawned %d", res.end, h.b.spawned())
	}
}

func TestMemModeChangeVerifiedBeforeSent(t *testing.T) {
	h := newMem(t, "ok")
	h.m.Warm(h.req(""))
	r := h.req("x")
	r.Mode = "plan"
	if res := h.ask(context.Background(), r); !res.end.OK || h.b.spawned() != 1 {
		t.Fatalf("%+v", res.end)
	}
	if got := h.b.session(0).entries(); got != "mode:plan turn:x" {
		t.Fatalf("log %q", got)
	}
	if st := h.m.Status(); st[0].Mode != "plan" {
		t.Fatalf("status %+v", st)
	}
	// warm never changes the mode
	w := h.req("")
	w.Mode = "manual"
	h.m.Warm(w)
	if got := h.b.session(0).entries(); got != "mode:plan turn:x" {
		t.Fatalf("warm changed the mode: %q", got)
	}
}

// A refused change replaces the session with one started in the mode,
// resuming the conversation once a turn ran (else presetting it again).
func TestMemModeRefusedRespawns(t *testing.T) {
	for _, setMode := range []string{"refuse", "silent"} {
		t.Run(setMode, func(t *testing.T) {
			h := newMem(t, "ok", func(o *Options) { o.SetModeTimeout = 100 * time.Millisecond })
			h.b.setMode = setMode
			h.ask(context.Background(), h.req("one"))
			r := h.req("two")
			r.Mode = "bypassPermissions"
			if res := h.ask(context.Background(), r); !res.end.OK || h.b.spawned() != 2 {
				t.Fatalf("%+v spawned %d", res.end, h.b.spawned())
			}
			s := h.b.session(1)
			if s.req.Mode != "bypassPermissions" || !s.req.Resume || s.req.SessionID != "22222222-reported" || s.entries() != "turn:two" {
				t.Fatalf("respawn %+v log %q", s.req, s.entries())
			}
			// closed in the background
			eventually(t, "old session closed", func() bool {
				return h.b.session(0).entries() == "turn:one mode:bypassPermissions close"
			})
		})
	}
}

func TestMemModeRefusedBeforeFirstTurnPresets(t *testing.T) {
	h := newMem(t, "ok")
	h.b.setMode = "refuse"
	h.m.Warm(h.req(""))
	r := h.req("x")
	r.Mode = "plan"
	if res := h.ask(context.Background(), r); !res.end.OK {
		t.Fatalf("%+v", res.end)
	}
	if s := h.b.session(1); s.req.Resume || s.req.SessionID != memSID {
		t.Fatalf("respawn %+v", s.req)
	}
}

func TestMemModeRefusedAndRespawnFails(t *testing.T) {
	h := newMem(t, "ok")
	h.b.setMode = "refuse"
	h.ask(context.Background(), h.req("one"))
	h.b.warmErr = errors.New("cannot start")
	r := h.req("two")
	r.Mode = "plan"
	res := h.ask(context.Background(), r)
	if !strings.HasPrefix(res.end.Reason, ReasonModeChangeFailed+": backend refused: no; restart failed: cannot start") || res.sent || len(res.evs) != 0 {
		t.Fatalf("%+v", res)
	}
	if st := h.m.Status(); len(st) != 0 {
		t.Fatalf("status %+v", st)
	}
}

func TestMemUnknownSessionOnResumeDrops(t *testing.T) {
	h := newMem(t, "unknown,ok")
	r := h.req("x")
	r.Resume = true
	res := h.ask(context.Background(), r)
	if res.end.Reason != ReasonUnknownSession || len(res.evs) != 0 {
		t.Fatalf("%+v", res)
	}
	if st := h.m.Status(); len(st) != 0 {
		t.Fatalf("status %+v", st)
	}
	eventually(t, "closed", func() bool { return strings.HasSuffix(h.b.session(0).entries(), "close") })
}

// A session that ends while idle is forgotten at once.
func TestMemIdleSessionEndIsDropped(t *testing.T) {
	h := newMem(t, "ok")
	h.m.Warm(h.req(""))
	h.b.session(0).end(&backend.ExitError{Code: 1})
	eventually(t, "drop", func() bool { return len(h.m.Status()) == 0 })
	if h.m.Warm(h.req("")); h.b.spawned() != 2 {
		t.Fatalf("spawned %d", h.b.spawned())
	}
}

func TestMemReplaceDropReapClose(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_000_000, 0)}
	h := newMem(t, "ok", func(o *Options) { o.Now, o.Idle = clk.Now, time.Minute })
	h.m.Warm(h.req(""))
	r := h.req("")
	r.Model = "other" // another fingerprint replaces the idle session
	h.m.Warm(r)
	eventually(t, "old closed", func() bool { return strings.HasSuffix(h.b.session(0).entries(), "close") })
	if end := h.m.Drop("k"); !end.OK || end.Reason != "" {
		t.Fatalf("%+v", end)
	}
	eventually(t, "dropped closed", func() bool { return strings.HasSuffix(h.b.session(1).entries(), "close") })
	h.m.Warm(h.req(""))
	clk.Add(2 * time.Minute)
	if h.m.Reap(); len(h.m.Status()) != 0 {
		t.Fatal("not reaped")
	}
	eventually(t, "reaped closed", func() bool { return h.m.running() == 0 })
}

func TestMemNotWarmable(t *testing.T) {
	backend.Register(plain{})
	defer backend.Unregister("plainfake")
	h := newMem(t, "ok")
	r := h.req("x")
	r.Backend = "plainfake"
	if end := h.m.Warm(r); end.Reason != ReasonNotWarmable {
		t.Fatalf("%+v", end)
	}
}

// An interrupt that arrives after the last pre-send check (here: while the
// sent frame is being written) reaches the session after the turn, never
// before it, where the backend would ignore it.
func TestMemInterruptWhileSendingFollowsTurn(t *testing.T) {
	h := newMem(t, "slow")
	var evs []event.Event
	end := h.m.ask(context.Background(), h.req("x"), askHooks{
		sent: func() error { h.m.Interrupt("k"); return nil }},
		func(e event.Event) error { evs = append(evs, e); return nil })
	if e, ok := last(evs).(event.Error); !end.OK || !ok || e.Kind != event.ErrInterrupted {
		t.Fatalf("%+v %#v", end, last(evs))
	}
	if got := h.b.session(0).entries(); got != "turn:x interrupt" {
		t.Fatalf("log %q", got)
	}
}

// An ignored interrupt kills the session at once even when no turn or mode
// change is running yet (no graceful stop), and no turn is sent.
//
// The hook waits for the "kill" log entry, which the fake writes before its
// session ends (Done closes after it), so Turn used to be able to slip in
// between and run a whole turn on the killed session. ask now checks
// p.killed (set before Kill is called) right before sending the turn.

func TestMemIgnoredInterruptBeforeTurnKills(t *testing.T) {
	h := newMem(t, "ok", func(o *Options) { o.InterruptTimeout = 50 * time.Millisecond })
	h.m.Warm(h.req(""))
	s := h.b.session(0)
	end := h.m.ask(context.Background(), h.req("x"), askHooks{
		sent: func() error {
			h.m.Interrupt("k")
			eventually(t, "kill", func() bool { return strings.Contains(s.entries(), "kill") })
			return nil
		}},
		func(event.Event) error { return nil })
	if end.Reason != ReasonKilled || strings.Contains(s.entries(), "turn:") {
		t.Fatalf("%+v log %q", end, s.entries())
	}
	if st := h.m.Status(); len(st) != 0 {
		t.Fatalf("status %+v", st)
	}
}
