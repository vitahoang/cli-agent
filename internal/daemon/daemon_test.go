//go:build !windows

package daemon

import (
	"errors"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
)

const fixtureSession = "be6e4af9-1eaf-4869-870e-f278f0bcb6fa"

func TestTwoAsksReuseOneProcess(t *testing.T) {
	h := newHarness(t, "t1,t2")
	evs, end := h.do(h.ask("remember plum"))
	if !end.OK || end.SessionID != fixtureSession {
		t.Fatalf("end %+v", end)
	}
	if got := texts(evs); got != "Got it: plum." {
		t.Fatalf("text %q", got)
	}
	if _, ok := last(evs).(event.Done); !ok {
		t.Fatalf("last event %#v", last(evs))
	}
	if s, ok := evs[0].(event.Session); !ok || s.ID != fixtureSession {
		t.Fatalf("first event %#v (want the init's session)", evs[0])
	}
	r := h.ask("what fruit?")
	r.Resume, r.SessionID = true, fixtureSession
	evs, end = h.do(r)
	if !end.OK || texts(evs) != "Plum" {
		t.Fatalf("second turn %+v %q", end, texts(evs))
	}
	if n := h.spawns(); n != 1 {
		t.Fatalf("spawns = %d, want 1", n)
	}
	if !h.stdinHas(`"content":"remember plum"`) || !h.stdinHas(`"content":"what fruit?"`) {
		t.Fatalf("stdin %v", h.stdinLines())
	}
}

func TestPresetSessionIDWhenNoneReported(t *testing.T) {
	// the unknown fixture reports no Session event; a non-resumed process
	// treats it as an ordinary error and ends with the preset id
	h := newHarness(t, "unknown")
	evs, end := h.do(h.ask("x"))
	if !end.OK || end.SessionID != h.req(OpAsk).SessionID {
		t.Fatalf("end %+v", end)
	}
	if e, ok := last(evs).(event.Error); !ok || e.Kind != event.ErrUnknownSession {
		t.Fatalf("last %#v", last(evs))
	}
}

func TestWarmReturnsAtOnceThenAskReuses(t *testing.T) {
	t.Setenv("FAKE_STARTUP", "700ms")
	h := newHarness(t, "t1")
	start := time.Now()
	_, end := h.do(h.req(OpWarm))
	if !end.OK {
		t.Fatalf("warm %+v", end)
	}
	if d := time.Since(start); d > 400*time.Millisecond {
		t.Fatalf("warm took %v", d)
	}
	eventually(t, "spawn", func() bool { return h.spawns() == 1 })
	_, end = h.do(h.ask("hi"))
	if !end.OK || h.spawns() != 1 {
		t.Fatalf("end %+v spawns %d", end, h.spawns())
	}
}

func TestWarmSpawnsWithRequestArgv(t *testing.T) {
	h := newHarness(t, "t1")
	r := h.req(OpWarm)
	r.Resume, r.Model, r.NoMCP = true, "opus", true
	h.do(r)
	eventually(t, "spawn", func() bool { return h.spawns() == 1 })
	b := readFile(t, h.spawnLog)
	for _, want := range []string{`"--input-format","stream-json"`, `"--resume","` + r.SessionID, `"--model=opus"`, `"--strict-mcp-config"`} {
		if !strings.Contains(b, want) {
			t.Errorf("spawn argv lacks %s: %s", want, b)
		}
	}
}

func TestModeChangeSendsControl(t *testing.T) {
	h := newHarness(t, "t1,t2")
	h.do(h.ask("one"))
	if h.stdinHas("set_permission_mode") {
		t.Fatal("mode control sent without a change")
	}
	r := h.ask("two")
	r.Mode = "acceptEdits"
	_, end := h.do(r)
	if !end.OK {
		t.Fatalf("end %+v", end)
	}
	if !h.stdinHas(`"subtype":"set_permission_mode"`) || !h.stdinHas(`"mode":"acceptEdits"`) {
		t.Fatalf("stdin %v", h.stdinLines())
	}
	// the control precedes the turn it applies to
	lines := h.stdinLines()
	if !strings.Contains(lines[1], "set_permission_mode") || !strings.Contains(lines[2], `"two"`) {
		t.Fatalf("order %v", lines)
	}
	if st := h.status(); len(st) != 1 || st[0].Mode != "acceptEdits" {
		t.Fatalf("status %+v", st)
	}
}

// Warm never writes control lines (only the ask owning the process's output
// can verify a mode change); the next ask with that mode applies it.
func TestWarmModeChangeAppliedByNextAsk(t *testing.T) {
	h := newHarness(t, "t1")
	h.do(h.req(OpWarm))
	r := h.req(OpWarm)
	r.Mode = "plan"
	if _, end := h.do(r); !end.OK {
		t.Fatalf("warm %+v", end)
	}
	eventually(t, "spawn", func() bool { return h.spawns() == 1 })
	time.Sleep(100 * time.Millisecond)
	if h.stdinHas("set_permission_mode") {
		t.Fatalf("warm wrote a control line: %v", h.stdinLines())
	}
	if st := h.status(); len(st) != 1 || st[0].Mode != "manual" {
		t.Fatalf("status %+v", st)
	}
	a := h.ask("x")
	a.Mode = "plan"
	if _, end := h.do(a); !end.OK || h.spawns() != 1 {
		t.Fatalf("ask %+v spawns %d", end, h.spawns())
	}
	lines := h.stdinLines()
	if len(lines) != 2 || !strings.Contains(lines[0], `"mode":"plan"`) || !strings.Contains(lines[1], `"x"`) {
		t.Fatalf("stdin %v", lines)
	}
}

// A second ask on a busy conversation is queued ({"queued":true} at once),
// then accepted and run on the same process once the first turn ended.
func TestConcurrentAskIsQueued(t *testing.T) {
	h := newHarness(t, "slow,t1")
	c, r := h.conn(h.ask("long"))
	defer c.Close()
	if f, err := ReadFrame(r); err != nil || !f.Accepted || f.Turn == 0 {
		t.Fatalf("first frame %+v %v", f, err)
	}
	eventually(t, "first turn running", func() bool { return h.stdinHas(`"long`) })
	c2, r2 := h.conn(h.ask("second"))
	defer c2.Close()
	if f, err := ReadFrame(r2); err != nil || !f.Queued {
		t.Fatalf("second's first frame %+v %v", f, err)
	}
	time.Sleep(100 * time.Millisecond)
	if h.stdinHas(`"second`) {
		t.Fatal("queued turn written while the first runs")
	}
	if _, end := h.do(h.req(OpInterrupt)); !end.OK {
		t.Fatalf("interrupt %+v", end)
	}
	if evs, end := h.collect(r); !end.OK || !isInterrupted(last(evs)) {
		t.Fatalf("first %+v %v", end, evs)
	}
	f, err := ReadFrame(r2)
	if err != nil || !f.Accepted {
		t.Fatalf("second accepted %+v %v", f, err)
	}
	if evs, end := h.collect(r2); !end.OK || texts(evs) == "" {
		t.Fatalf("second %+v %v", end, evs)
	}
	if h.spawns() != 1 {
		t.Fatalf("spawns %d", h.spawns())
	}
}

// An interrupt naming an earlier turn does not reach the turn running now.
func TestInterruptForOtherTurnIgnored(t *testing.T) {
	h := newHarness(t, "slow")
	c, r := h.conn(h.ask("long"))
	defer c.Close()
	f, _ := ReadFrame(r)
	ir := h.req(OpInterrupt)
	ir.Turn = f.Turn + 1
	if _, end := h.do(ir); !end.OK || end.Reason != ReasonNotRunning {
		t.Fatalf("other turn %+v", end)
	}
	ir.Turn = f.Turn
	if _, end := h.do(ir); !end.OK || end.Reason != "" {
		t.Fatalf("own turn %+v", end)
	}
	if evs, end := h.collect(r); !end.OK || !isInterrupted(last(evs)) {
		t.Fatalf("%+v %v", end, evs)
	}
}

func isInterrupted(e event.Event) bool {
	er, ok := e.(event.Error)
	return ok && er.Kind == event.ErrInterrupted
}

func TestInterruptEndsTurnAndKeepsProcess(t *testing.T) {
	h := newHarness(t, "slow,t1")
	c, r := h.conn(h.ask("long"))
	defer c.Close()
	if _, err := ReadFrame(r); err != nil {
		t.Fatal(err)
	}
	_, iend := h.do(Request{V: Version, Op: OpInterrupt, Key: "k1-claude"})
	if !iend.OK {
		t.Fatalf("interrupt %+v", iend)
	}
	evs, end := h.collect(r)
	if !end.OK {
		t.Fatalf("end %+v", end)
	}
	if e, ok := last(evs).(event.Error); !ok || e.Kind != event.ErrInterrupted {
		t.Fatalf("last %#v", last(evs))
	}
	if !h.stdinHas(`"subtype":"interrupt"`) {
		t.Fatalf("stdin %v", h.stdinLines())
	}
	_, end = h.do(h.ask("again"))
	if !end.OK || h.spawns() != 1 {
		t.Fatalf("after interrupt: %+v spawns %d", end, h.spawns())
	}
}

func TestInterruptIgnoredKillsProcess(t *testing.T) {
	h := newHarness(t, "ignore;t1", func(o *Options) { o.InterruptTimeout = 200 * time.Millisecond })
	c, r := h.conn(h.ask("long"))
	defer c.Close()
	if _, err := ReadFrame(r); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	h.do(Request{V: Version, Op: OpInterrupt, Key: "k1-claude"})
	_, end := h.collect(r)
	if end.OK || end.Reason != ReasonKilled {
		t.Fatalf("end %+v", end)
	}
	if d := time.Since(start); d < 150*time.Millisecond || d > 3*time.Second {
		t.Fatalf("killed after %v", d)
	}
	if st := h.status(); len(st) != 0 {
		t.Fatalf("killed process still listed: %+v", st)
	}
	_, end = h.do(h.ask("again"))
	if !end.OK || h.spawns() != 2 {
		t.Fatalf("respawn: %+v spawns %d", end, h.spawns())
	}
}

func TestInterruptWithoutTurn(t *testing.T) {
	h := newHarness(t, "t1")
	_, end := h.do(Request{V: Version, Op: OpInterrupt, Key: "nope"})
	if !end.OK || end.Reason != ReasonNotRunning {
		t.Fatalf("end %+v", end)
	}
}

func TestBackendDiesMidTurn(t *testing.T) {
	h := newHarness(t, "die;t1")
	evs, end := h.do(h.ask("x"))
	if end.OK || !strings.Contains(end.Reason, "exited") || !strings.Contains(end.Reason, "boom") {
		t.Fatalf("end %+v", end)
	}
	for _, e := range evs {
		switch e.(type) {
		case event.Done, event.Error:
			t.Fatalf("terminal event from a dead process: %#v", e)
		}
	}
	if st := h.status(); len(st) != 0 {
		t.Fatalf("dead process listed: %+v", st)
	}
	_, end = h.do(h.ask("again"))
	if !end.OK || h.spawns() != 2 {
		t.Fatalf("respawn: %+v spawns %d", end, h.spawns())
	}
}

func TestClientDisconnectInterrupts(t *testing.T) {
	h := newHarness(t, "slow,t1")
	c, r := h.conn(h.ask("long"))
	// Close only once the turn reached the backend: a client gone before
	// that (e.g. right after accepted) gets no turn at all, so there would
	// be nothing to interrupt (the daemon's pre-send checks).
	for {
		f, err := ReadFrame(r)
		if err != nil {
			t.Fatal(err)
		}
		if f.Sent {
			break
		}
	}
	eventually(t, "the turn on stdin", func() bool { return h.stdinHas("long") })
	c.Close()
	eventually(t, "interrupt on stdin", func() bool { return h.stdinHas(`"subtype":"interrupt"`) })
	eventually(t, "turn end", func() bool {
		st := h.status()
		return len(st) == 1 && !st[0].Busy
	})
	_, end := h.do(h.ask("again"))
	if !end.OK || h.spawns() != 1 {
		t.Fatalf("after disconnect: %+v spawns %d", end, h.spawns())
	}
}

func TestUnknownSessionOnResumeDropsProcess(t *testing.T) {
	h := newHarness(t, "unknown;t1")
	r := h.ask("x")
	r.Resume = true
	evs, end := h.do(r)
	if end.OK || end.Reason != ReasonUnknownSession {
		t.Fatalf("end %+v", end)
	}
	for _, e := range evs {
		if _, ok := e.(event.Error); ok {
			t.Fatalf("unknown-session error forwarded: %#v", e)
		}
	}
	eventually(t, "drop", func() bool { return len(h.status()) == 0 })
	r = h.ask("x")
	r.SessionID = "22222222-2222-4222-8222-222222222222"
	_, end = h.do(r)
	if !end.OK || h.spawns() != 2 {
		t.Fatalf("retry %+v spawns %d", end, h.spawns())
	}
	if !strings.Contains(readFile(t, h.spawnLog), `"--session-id","22222222`) {
		t.Fatal("retry did not preset the new id")
	}
}

func TestNewSessionIDReplacesProcess(t *testing.T) {
	h := newHarness(t, "t1")
	h.do(h.ask("x"))
	r := h.ask("y")
	r.SessionID = "33333333-3333-4333-8333-333333333333"
	_, end := h.do(r)
	if !end.OK || h.spawns() != 2 {
		t.Fatalf("%+v spawns %d", end, h.spawns())
	}
	if st := h.status(); len(st) != 1 {
		t.Fatalf("status %+v", st)
	}
}

func TestStatusListsProcesses(t *testing.T) {
	h := newHarness(t, "t1")
	if st := h.status(); len(st) != 0 {
		t.Fatalf("status %+v", st)
	}
	h.do(h.ask("x"))
	st := h.status()
	if len(st) != 1 {
		t.Fatalf("status %+v", st)
	}
	p := st[0]
	if p.Key != "k1-claude" || p.Backend != "claude" || p.Mode != "manual" || p.SessionID != fixtureSession || p.Busy || p.PID <= 0 {
		t.Fatalf("status %+v", p)
	}
}

func TestNotWarmable(t *testing.T) {
	backend.Register(plain{})
	defer backend.Unregister("plainfake")
	h := newHarness(t, "t1")
	r := h.ask("x")
	r.Backend = "plainfake"
	if _, end := h.do(r); end.OK || end.Reason != ReasonNotWarmable {
		t.Fatalf("end %+v", end)
	}
	r.Op = OpWarm
	if _, end := h.do(r); end.OK || end.Reason != ReasonNotWarmable {
		t.Fatalf("warm end %+v", end)
	}
}

func TestBadRequests(t *testing.T) {
	h := newHarness(t, "t1")
	r := h.ask("x")
	r.V = Version + 1
	if _, end := h.do(r); end.OK || end.Reason != ReasonVersion || end.V != Version {
		t.Fatalf("version: %+v", end)
	}
	for name, mut := range map[string]func(*Request){
		"op":      func(r *Request) { r.Op = "dance" },
		"key":     func(r *Request) { r.Key = "" },
		"backend": func(r *Request) { r.Backend = "nope" },
		"mode":    func(r *Request) { r.Mode = "yolo" },
		"cwd":     func(r *Request) { r.Cwd = "rel" },
	} {
		r := h.ask("x")
		mut(&r)
		if _, end := h.do(r); end.OK || !strings.HasPrefix(end.Reason, ReasonBadRequest) {
			t.Errorf("%s: %+v", name, end)
		}
	}
	if h.spawns() != 0 {
		t.Fatalf("spawned on a bad request")
	}
}

func TestPeerUIDRejected(t *testing.T) {
	h := newHarness(t, "t1", func(o *Options) {
		o.PeerUID = func(net.Conn) (int, error) { return 4242, nil }
		o.UID = 1000
	})
	_, end := h.do(h.ask("x"))
	if end.OK || end.Reason != ReasonForbidden || h.spawns() != 0 {
		t.Fatalf("end %+v spawns %d", end, h.spawns())
	}
	h2 := newHarness(t, "t1", func(o *Options) {
		o.PeerUID = func(net.Conn) (int, error) { return 0, errors.New("no creds") }
	})
	if _, end := h2.do(h2.ask("x")); end.OK || end.Reason != ReasonForbidden {
		t.Fatalf("cred error: %+v", end)
	}
}

func TestPeerUIDReal(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("peer credentials unsupported")
	}
	path := shortDir(t) + "/p.sock"
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := net.Dial("unix", path)
		if err == nil {
			time.Sleep(200 * time.Millisecond)
			c.Close()
		}
	}()
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	uid, err := peerUID(c)
	if err != nil || uid != os.Getuid() {
		t.Fatalf("uid %d err %v", uid, err)
	}
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (f *fakeClock) Now() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }
func (f *fakeClock) Add(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func TestIdleReaperAndExit(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_000_000, 0)}
	tick := make(chan time.Time)
	h := newHarness(t, "t1", func(o *Options) {
		o.Idle = 10 * time.Minute
		o.Now = clk.Now
		o.ReapTick = tick
	})
	h.do(h.ask("x"))
	clk.Add(9 * time.Minute)
	tick <- time.Time{}
	if st := h.status(); len(st) != 1 || st[0].IdleSeconds != 540 {
		t.Fatalf("reaped too early: %+v", st)
	}
	clk.Add(2 * time.Minute)
	tick <- time.Time{}
	eventually(t, "reap", func() bool { return len(h.status()) == 0 })
	eventually(t, "stdin closed (fake exits)", func() bool { return h.mgr.running() == 0 })
	select {
	case err := <-h.served:
		t.Fatalf("Serve returned before the empty period: %v", err)
	default:
	}
	clk.Add(10 * time.Minute)
	tick <- time.Time{}
	select {
	case err := <-h.served:
		h.served <- err // for cleanup
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after empty+idle")
	}
}

func TestStopOpExitsAndKillsProcesses(t *testing.T) {
	before := runtime.NumGoroutine()
	h := newHarness(t, "slow")
	c, r := h.conn(h.ask("long"))
	defer c.Close()
	if _, err := ReadFrame(r); err != nil {
		t.Fatal(err)
	}
	if _, end := h.do(Request{V: Version, Op: OpStop}); !end.OK {
		t.Fatalf("stop %+v", end)
	}
	select {
	case err := <-h.served:
		h.served <- err
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return after stop")
	}
	if n := h.mgr.running(); n != 0 {
		t.Fatalf("%d processes still running", n)
	}
	c.Close()
	eventually(t, "goroutines to settle", func() bool { return runtime.NumGoroutine() <= before })
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
