//go:build !windows

package daemon

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
)

// stuckTurn starts an ask whose 1 MB prompt cannot be written: the backend
// sleeps before reading stdin, so the turn write blocks on a full pipe.
func stuckTurn(t *testing.T, opts ...hopt) (*harness, net.Conn) {
	t.Helper()
	t.Setenv("FAKE_STARTUP", "60s")
	h := newHarness(t, "t1", opts...)
	c, r := h.conn(h.ask(strings.Repeat("a", 1<<20)))
	f, err := ReadFrame(r)
	if err != nil || !f.Accepted {
		t.Fatalf("first frame %+v %v", f, err)
	}
	eventually(t, "busy", func() bool { st := h.status(); return len(st) == 1 && st[0].Busy })
	time.Sleep(100 * time.Millisecond) // the write is now blocked
	return h, c
}

// Item 1: a blocked stdin write must not wedge the conversation.
func TestBlockedTurnWriteClientGoneKills(t *testing.T) {
	h, c := stuckTurn(t, func(o *Options) { o.InterruptTimeout = 300 * time.Millisecond })
	c.Close()
	start := time.Now()
	eventually(t, "process dropped", func() bool { return len(h.status()) == 0 })
	eventually(t, "process gone", func() bool { return h.mgr.running() == 0 })
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestBlockedTurnWriteShutdown(t *testing.T) {
	h, _ := stuckTurn(t)
	start := time.Now()
	h.cancel()
	select {
	case err := <-h.served:
		h.served <- err
	case <-time.After(6 * time.Second):
		t.Fatal("Serve blocked by a stuck stdin write")
	}
	t.Logf("Serve returned after %v", time.Since(start))
}

// Item 12: control ops answer at once while a turn is (even stuck) running.
func TestOpsAnswerFastDuringTurn(t *testing.T) {
	h, _ := stuckTurn(t)
	timed := func(name string, f func()) {
		t.Helper()
		start := time.Now()
		f()
		if d := time.Since(start); d > 100*time.Millisecond {
			t.Errorf("%s took %v", name, d)
		}
	}
	timed("status", func() { h.status() })
	timed("warm", func() {
		r := h.req(OpWarm)
		r.Mode = "plan"
		if _, end := h.do(r); !end.OK {
			t.Errorf("warm %+v", end)
		}
	})
	timed("drop busy", func() {
		if _, end := h.do(Request{V: Version, Op: OpDrop, Key: "k1-claude"}); end.Reason != ReasonBusy {
			t.Errorf("drop %+v", end)
		}
	})
	timed("interrupt", func() {
		if _, end := h.do(Request{V: Version, Op: OpInterrupt, Key: "k1-claude"}); !end.OK {
			t.Errorf("interrupt %+v", end)
		}
	})
	timed("stop", func() {
		if _, end := h.do(Request{V: Version, Op: OpStop}); !end.OK {
			t.Errorf("stop %+v", end)
		}
	})
}

func TestAskSendsAcceptedFirst(t *testing.T) {
	h := newHarness(t, "t1")
	_, r := h.conn(h.ask("x"))
	f, err := ReadFrame(r)
	if err != nil || !f.Accepted || f.Event != nil || f.End != nil {
		t.Fatalf("first frame %+v %v", f, err)
	}
	// a refused ask gets no accepted frame
	bad := h.ask("x")
	bad.Key = ""
	_, r = h.conn(bad)
	if f, err := ReadFrame(r); err != nil || f.Accepted || f.End == nil {
		t.Fatalf("bad request frame %+v %v", f, err)
	}
}

// Item 2: a refused mode change is never silently ignored.
func TestSetModeRefusedRespawnsWithMode(t *testing.T) {
	t.Setenv("FAKE_SETMODE", "fail:bypassPermissions")
	h := newHarness(t, "t1;t2")
	if _, end := h.do(h.ask("one")); !end.OK {
		t.Fatalf("one %+v", end)
	}
	r := h.ask("two")
	r.Mode, r.Resume, r.SessionID = "bypassPermissions", true, fixtureSession
	evs, end := h.do(r)
	if !end.OK || texts(evs) != "Plum" {
		t.Fatalf("two %+v %q", end, texts(evs))
	}
	if !h.stdinHas(`"mode":"bypassPermissions"`) {
		t.Fatal("no mode change attempted on the warm process")
	}
	spawns := strings.Split(strings.TrimSpace(readFile(t, h.spawnLog)), "\n")
	if len(spawns) != 2 || !strings.Contains(spawns[1], `"--permission-mode=bypassPermissions"`) ||
		!strings.Contains(spawns[1], `"--resume","`+fixtureSession+`"`) {
		t.Fatalf("spawns %v", spawns)
	}
	if st := h.status(); len(st) != 1 || st[0].Mode != "bypassPermissions" {
		t.Fatalf("status %+v", st)
	}
}

func TestSetModeUnconfirmedRespawns(t *testing.T) {
	t.Setenv("FAKE_SETMODE", "silent")
	h := newHarness(t, "t1;t2", func(o *Options) { o.SetModeTimeout = 300 * time.Millisecond })
	h.do(h.ask("one"))
	r := h.ask("two")
	r.Mode, r.Resume, r.SessionID = "plan", true, fixtureSession
	evs, end := h.do(r)
	if !end.OK || texts(evs) != "Plum" || h.spawns() != 2 {
		t.Fatalf("%+v %q spawns %d", end, texts(evs), h.spawns())
	}
	if !strings.Contains(readFile(t, h.spawnLog), `"--permission-mode=plan"`) {
		t.Fatal("respawn lacks the mode")
	}
}

// Before any turn the preset id does not exist yet, so the respawn presets
// it again instead of resuming it.
func TestSetModeRefusedBeforeFirstTurnPresets(t *testing.T) {
	t.Setenv("FAKE_SETMODE", "fail:plan")
	h := newHarness(t, "t1")
	h.do(h.req(OpWarm))
	eventually(t, "spawn", func() bool { return h.spawns() == 1 })
	r := h.ask("x")
	r.Mode = "plan"
	if _, end := h.do(r); !end.OK || h.spawns() != 2 {
		t.Fatalf("%+v spawns %d", end, h.spawns())
	}
	spawns := strings.Split(strings.TrimSpace(readFile(t, h.spawnLog)), "\n")
	if !strings.Contains(spawns[1], `"--session-id","`+r.SessionID) || !strings.Contains(spawns[1], `"--permission-mode=plan"`) {
		t.Fatalf("respawn %s", spawns[1])
	}
}

func TestSetModeRefusedAndRespawnFails(t *testing.T) {
	t.Setenv("FAKE_SETMODE", "fail:plan")
	h := newHarness(t, "t1")
	h.do(h.ask("one"))
	if err := os.Remove(h.cwd); err != nil { // the respawn cannot chdir
		t.Fatal(err)
	}
	r := h.ask("two")
	r.Mode = "plan"
	evs, end := h.do(r)
	if end.OK || !strings.HasPrefix(end.Reason, ReasonModeChangeFailed) || len(evs) != 0 {
		t.Fatalf("%+v %v", end, evs)
	}
	if h.stdinHas(`"two"`) {
		t.Fatal("turn sent despite the failed mode change")
	}
	if st := h.status(); len(st) != 0 {
		t.Fatalf("status %+v", st)
	}
}

// Items 3+4: warm never writes control lines, so racing warms cannot change
// a turn's mode (and Warm reads p.sessionID under the lock: run with -race).
func TestWarmNeverChangesTurnMode(t *testing.T) {
	h := newHarness(t, "t1,t2")
	h.do(h.req(OpWarm))
	for i := 0; i < 5; i++ {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); r := h.req(OpWarm); r.Mode = "plan"; h.do(r) }()
		go func() { defer wg.Done(); r := h.ask("x"); r.Mode = "acceptEdits"; h.do(r) }()
		wg.Wait()
	}
	if h.stdinHas(`"mode":"plan"`) {
		t.Fatalf("warm wrote a mode change: %v", h.stdinLines())
	}
	if st := h.status(); len(st) != 1 || st[0].Mode != "acceptEdits" {
		t.Fatalf("status %+v", st)
	}
}

// Item 6: the request's env is the process's env and its PATH finds the binary.
func TestEnvPerRequest(t *testing.T) {
	h := newHarness(t, "t1")
	env := append(os.Environ(), "FAKE_MARK=one")
	t.Setenv("PATH", t.TempDir()) // the daemon's own PATH has no claude
	r := h.ask("x")
	r.Env = env
	if _, end := h.do(r); !end.OK {
		t.Fatalf("%+v", end)
	}
	if !strings.Contains(readFile(t, h.spawnLog), `"mark":"one"`) {
		t.Fatalf("env not passed: %s", readFile(t, h.spawnLog))
	}
	// same env: reused; another env: replaced (item 7)
	if _, end := h.do(r); !end.OK || h.spawns() != 1 {
		t.Fatalf("%+v spawns %d", end, h.spawns())
	}
	r.Env = append(os.Environ(), "FAKE_MARK=two", "PATH="+h.bin)
	if _, end := h.do(r); !end.OK || h.spawns() != 2 {
		t.Fatalf("%+v spawns %d", end, h.spawns())
	}
	if !strings.Contains(readFile(t, h.spawnLog), `"mark":"two"`) {
		t.Fatal("new env not used")
	}
}

func TestEnvHash(t *testing.T) {
	base := envHash([]string{"A=1", "PATH=/bin", "_=/usr/bin/cli-agent", "OLDPWD=/a"})
	if envHash([]string{"PATH=/bin", "A=1", "_=/x", "OLDPWD=/b"}) != base || envHash([]string{"A=1", "PATH=/bin"}) != base {
		t.Error("order or shell bookkeeping changed the hash")
	}
	if envHash([]string{"A=2", "PATH=/bin"}) == base || envHash([]string{"A=1", "PATH=/usr/bin"}) == base {
		t.Error("a real change kept the hash")
	}
	for _, kv := range []string{"CLI_AGENT_LAST_CMD=make", "CLI_AGENT_LAST_EXIT=2", "PWD=/x", "SHLVL=3",
		"TMUX_PANE=%3", "WINDOWID=7", "KITTY_WINDOW_ID=2", "WEZTERM_PANE=4", "TERM_SESSION_ID=w0",
		"ITERM_SESSION_ID=w1", "GHOSTTY_SURFACE_ID=9", "SSH_CONNECTION=a b", "SSH_CLIENT=a", "SSH_TTY=/dev/pts/1",
		"COLUMNS=80", "LINES=24", "ZLE_STATE=x", "CLI_AGENT_IN_TURN=1"} {
		if envHash([]string{"A=1", "PATH=/bin", kv}) != base {
			t.Errorf("volatile %s changed the hash", kv)
		}
	}
	if envHash([]string{"A=1", "PATH=/bin", "HTTPS_PROXY=http://p"}) == base {
		t.Error("a non-volatile variable must count")
	}
}

// Item 7: model/no_mcp changes replace an idle process; while busy the ask
// queues (and replaces the process at the front), warm changes nothing.
func TestFingerprintChange(t *testing.T) {
	h := newHarness(t, "t1;t1,slow")
	h.do(h.ask("x"))
	r := h.ask("y")
	r.Model = "opus"
	if _, end := h.do(r); !end.OK || h.spawns() != 2 {
		t.Fatalf("model change: %+v spawns %d", end, h.spawns())
	}
	c, cr := h.conn(r) // slow turn on the second process
	defer c.Close()
	ReadFrame(cr)
	r2 := h.ask("z")
	r2.Model, r2.NoMCP = "opus", true
	w := r2
	w.Op = OpWarm
	if _, end := h.do(w); !end.OK || end.Reason != ReasonBusy || h.spawns() != 2 {
		t.Fatalf("warm busy: %+v spawns %d", end, h.spawns())
	}
	c2, cr2 := h.conn(r2)
	defer c2.Close()
	if f, err := ReadFrame(cr2); err != nil || !f.Queued {
		t.Fatalf("queued: %+v %v", f, err)
	}
	h.do(h.req(OpInterrupt))
	if _, end := h.collect(cr2); !end.OK || h.spawns() != 3 {
		t.Fatalf("queued ask: %+v spawns %d", end, h.spawns())
	}
}

// Item 8.
func TestShutdownReasonForPendingRequest(t *testing.T) {
	h := newHarness(t, "t1")
	c, err := net.Dial("unix", h.sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	time.Sleep(50 * time.Millisecond)
	h.cancel()
	f, err := ReadFrame(bufio.NewReader(c))
	if err != nil || f.End == nil || f.End.Reason != ReasonShuttingDown {
		t.Fatalf("frame %+v end %+v err %v", f, f.End, err)
	}
}

// Item 9: a stalled client is cut off without an End frame.
func TestStalledClientClosedWithoutEnd(t *testing.T) {
	h := newHarness(t, "big", func(o *Options) { o.WriteTimeout = 300 * time.Millisecond })
	c, r := h.conn(h.ask("x"))
	eventually(t, "turn start", func() bool { st := h.status(); return len(st) == 1 && st[0].Busy })
	eventually(t, "interrupt", func() bool { return h.stdinHas(`"subtype":"interrupt"`) })
	eventually(t, "turn end", func() bool {
		st := h.status()
		return len(st) == 1 && !st[0].Busy
	})
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		f, err := ReadFrame(r)
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal("connection not closed")
			}
			return // EOF: closed, as wanted
		}
		if f.End != nil {
			t.Fatalf("End written after a failed write: %+v", f.End)
		}
	}
}

// Item 10: an idle process that exits is forgotten; a turn write that fails
// still recovers the result the process printed before dying.
func TestIdleProcessExitIsDropped(t *testing.T) {
	h := newHarness(t, "exitunknown")
	r := h.req(OpWarm)
	r.Resume = true
	h.do(r)
	eventually(t, "dead process dropped", func() bool { return h.spawns() == 1 && len(h.status()) == 0 })
	a := h.ask(strings.Repeat("b", 1<<20))
	a.Resume = true
	if _, end := h.do(a); end.Reason != ReasonUnknownSession || h.spawns() != 2 {
		t.Fatalf("%+v spawns %d", end, h.spawns())
	}
}

func TestTurnWriteEPIPERecoversUnknownSession(t *testing.T) {
	h := newHarness(t, "exitunknown")
	a := h.ask(strings.Repeat("b", 1<<20))
	a.Resume = true
	if _, end := h.do(a); end.Reason != ReasonUnknownSession {
		t.Fatalf("%+v", end)
	}
}

// Item 11.
func TestDropOp(t *testing.T) {
	h := newHarness(t, "t1")
	if _, end := h.do(Request{V: Version, Op: OpDrop, Key: "k1-claude"}); !end.OK || end.Reason != ReasonNotRunning {
		t.Fatalf("drop nothing %+v", end)
	}
	h.do(h.ask("x"))
	if _, end := h.do(Request{V: Version, Op: OpDrop, Key: "k1-claude"}); !end.OK || end.Reason != "" {
		t.Fatalf("drop %+v", end)
	}
	if st := h.status(); len(st) != 0 {
		t.Fatalf("status %+v", st)
	}
	eventually(t, "stopped", func() bool { return h.mgr.running() == 0 })
	if _, end := h.do(Request{V: Version, Op: OpDrop}); !strings.HasPrefix(end.Reason, ReasonBadRequest) {
		t.Fatalf("drop without key %+v", end)
	}
}

// Item 13.
func TestPanicEndsInternal(t *testing.T) {
	h := newHarness(t, "t1", func(o *Options) {
		o.Backends = func(name string) (backend.Backend, bool) {
			if name == "boom" {
				panic("secret prompt text")
			}
			return backend.Get(name)
		}
	})
	r := h.ask("x")
	r.Backend = "boom"
	if _, end := h.do(r); end.Reason != ReasonInternal {
		t.Fatalf("%+v", end)
	}
	if _, end := h.do(h.ask("x")); !end.OK {
		t.Fatalf("daemon unusable after a panic: %+v", end)
	}
}

// Item 15.
func TestValidatesSessionIDAndModel(t *testing.T) {
	h := newHarness(t, "t1")
	for name, mut := range map[string]func(*Request){
		"session not uuid": func(r *Request) { r.SessionID = "../../etc/passwd" },
		"session flag":     func(r *Request) { r.SessionID = "--dangerously-skip-permissions" },
		"model flag":       func(r *Request) { r.Model = "-x" },
	} {
		for _, op := range []string{OpAsk, OpWarm} {
			r := h.ask("x")
			r.Op = op
			mut(&r)
			if _, end := h.do(r); end.OK || !strings.HasPrefix(end.Reason, ReasonBadRequest) {
				t.Errorf("%s %s: %+v", name, op, end)
			}
		}
	}
	if h.spawns() != 0 {
		t.Fatal("spawned on a bad request")
	}
}

// A mode starting with "-" is refused before any backend sees it.
func TestModeStartingWithDashRejected(t *testing.T) {
	h := newHarness(t, "t1")
	for _, op := range []string{OpAsk, OpWarm} {
		r := h.ask("x")
		r.Op, r.Mode = op, "--dangerously-skip-permissions"
		if _, end := h.do(r); end.OK || end.Reason != ReasonBadRequest+": mode must not start with '-'" {
			t.Errorf("%s: %+v", op, end)
		}
	}
	if h.spawns() != 0 {
		t.Fatal("spawned on a bad request")
	}
}

// Item 16: the stderr tail in a death reason is the current turn's only.
func TestStderrTailPerTurn(t *testing.T) {
	h := newHarness(t, "noisy,die")
	h.do(h.ask("one"))
	_, end := h.do(h.ask("two"))
	if !strings.Contains(end.Reason, "boom") || strings.Contains(end.Reason, "old-noise") {
		t.Fatalf("%+v", end)
	}
}

func TestWarmUpdatesLastUsed(t *testing.T) {
	clk := &fakeClock{now: time.Unix(1_000_000, 0)}
	tick := make(chan time.Time)
	h := newHarness(t, "t1", func(o *Options) { o.Now, o.ReapTick = clk.Now, tick })
	h.do(h.ask("x"))
	clk.Add(9 * time.Minute)
	h.do(h.req(OpWarm))
	clk.Add(2 * time.Minute)
	tick <- time.Time{}
	if st := h.status(); len(st) != 1 || st[0].IdleSeconds != 120 {
		t.Fatalf("warm did not refresh: %+v", st)
	}
}

type tempErr struct{}

func (tempErr) Error() string   { return "accept: too many open files" }
func (tempErr) Temporary() bool { return true }
func (tempErr) Timeout() bool   { return false }

type flakyListener struct {
	net.Listener
	fails atomic.Int32
}

func (l *flakyListener) Accept() (net.Conn, error) {
	if l.fails.Add(-1) >= 0 {
		return nil, tempErr{}
	}
	return l.Listener.Accept()
}

func TestAcceptRetriesTemporaryErrors(t *testing.T) {
	sock := shortDir(t) + "/d.sock"
	ln, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	fl := &flakyListener{Listener: ln}
	fl.fails.Store(3)
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, fl, NewManager(Options{})) }()
	h := &harness{t: t, sock: sock}
	if st := h.status(); len(st) != 0 {
		t.Fatalf("status %+v", st)
	}
	cancel()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}

// {"sent":true} comes after accepted, after a mode change was verified, and
// before the first event of the turn; an interrupt before the turn was
// written gives no sent frame.
func TestAskSentFrame(t *testing.T) {
	h := newHarness(t, "t1,t2")
	order := func(req Request) []string {
		c, r := h.conn(req)
		defer c.Close()
		var got []string
		for {
			f, err := ReadFrame(r)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case f.Accepted:
				got = append(got, "accepted")
			case f.Sent:
				got = append(got, "sent")
			case f.Event != nil:
				if len(got) == 0 || got[len(got)-1] != "event" {
					got = append(got, "event")
				}
			case f.End != nil:
				return append(got, "end")
			}
		}
	}
	if got := strings.Join(order(h.ask("one")), ","); got != "accepted,sent,event,end" {
		t.Fatalf("first turn: %s", got)
	}
	r := h.ask("two")
	r.Mode = "plan" // a verified mode change happens before sent
	if got := strings.Join(order(r), ","); got != "accepted,sent,event,end" {
		t.Fatalf("mode change turn: %s", got)
	}
	if !h.stdinHas(`"mode":"plan"`) {
		t.Fatal("mode was not changed")
	}
}

func TestClientAskReportsAcceptedAndSent(t *testing.T) {
	sock := filepath.Join(shortDir(t), "c.sock")
	ln, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = bufio.NewReader(c).ReadString('\n')
		c.Write([]byte(`{"accepted":true}` + "\n" + `{"sent":true}` + "\n" + `{"event":{"kind":"done"}}` + "\n" + `{"end":{"ok":true}}` + "\n"))
	}()
	var got []string
	_, err = Client{Socket: sock}.Ask(context.Background(), Request{Op: OpAsk, Key: "k"}, AskHandler{
		Accepted: func(uint64) { got = append(got, "accepted") },
		Sent:     func() { got = append(got, "sent") },
		Event:    func(event.Event) { got = append(got, "event") },
	})
	if err != nil || strings.Join(got, ",") != "accepted,sent,event" {
		t.Fatalf("err=%v got=%v", err, got)
	}
}
