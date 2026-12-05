//go:build !windows

package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
)

// TestMain lets the test binary double as a warm `claude` replaying the
// testdata fixtures when CLAUDE_FAKE_WARM is set.
//
//	FAKE_TURNS    comma list, one per user turn (the last repeats):
//	              t1, t2  turn 1/2 of warm_two_turns.jsonl
//	              slow    warm_interrupt.jsonl's head; on an interrupt, its tail
//	              ignore  the same head, then never ends the turn
//	              die     half of t1, "boom" on stderr, exit 3
//	FAKE_SETMODE  "" success (after a noise line and a stray response);
//	              "fail" warm_setmode_error.jsonl's refusal; "silent" no answer
//	FAKE_STDIN    file every stdin line is appended to
//	FAKE_NOREAD   if set: print turn 1 at once, never read stdin
//	FAKE_EOF      "hang": keep running after stdin ends
//	FAKE_HOLDER   file: start a grandchild in its own session that keeps
//	              stdout open (an escaped background job); its pid goes there
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_SLEEPER") != "" {
		time.Sleep(time.Minute)
		return
	}
	if os.Getenv("CLAUDE_FAKE_WARM") != "" {
		fakeClaude()
		return
	}
	os.Exit(m.Run())
}

func fakeFixture(name string) string {
	b, err := os.ReadFile(filepath.Join(os.Getenv("FAKE_FIXDIR"), name))
	if err != nil {
		panic(err)
	}
	return string(b)
}

func fakeClaude() {
	var turns []string // warm_two_turns.jsonl split after each result line
	var cur strings.Builder
	for _, l := range strings.SplitAfter(fakeFixture("warm_two_turns.jsonl"), "\n") {
		cur.WriteString(l)
		if strings.Contains(l, `"type":"result"`) {
			turns = append(turns, cur.String())
			cur.Reset()
		}
	}
	intr := fakeFixture("warm_interrupt.jsonl")
	i := strings.Index(intr, `"type":"control_response"`)
	i = strings.LastIndex(intr[:i], "\n") + 1
	intHead, intTail := intr[:i], intr[i:]
	refusal := strings.Split(fakeFixture("warm_setmode_error.jsonl"), "\n")[1]

	plan := strings.Split(os.Getenv("FAKE_TURNS"), ",")
	out := os.Stdout
	if f := os.Getenv("FAKE_HOLDER"); f != "" {
		h := exec.Command(os.Args[0])
		h.Env = []string{"FAKE_SLEEPER=1"}
		h.Stdout = os.Stdout
		h.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // out of the process group
		if err := h.Start(); err != nil {
			panic(err)
		}
		os.WriteFile(f, []byte(strconv.Itoa(h.Process.Pid)), 0o644)
	}
	if os.Getenv("FAKE_NOREAD") != "" {
		out.WriteString(turns[0]) // answers without ever reading stdin
		time.Sleep(time.Hour)
	}
	in := bufio.NewReader(os.Stdin)
	type msg struct {
		Type      string `json:"type"`
		RequestID string `json:"request_id"`
		Request   struct {
			Subtype string `json:"subtype"`
		} `json:"request"`
	}
	// next returns the next stdin line that is not a mode change, answering
	// mode changes on the way; it exits at EOF.
	next := func() msg {
		for {
			l, err := in.ReadString('\n')
			if l != "" {
				if f, e := os.OpenFile(os.Getenv("FAKE_STDIN"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); e == nil {
					f.WriteString(l)
					f.Close()
				}
			}
			if err != nil {
				if os.Getenv("FAKE_EOF") == "hang" {
					time.Sleep(time.Hour) // ignores the end of stdin; only a kill ends it
				}
				os.Exit(0)
			}
			var m msg
			_ = json.Unmarshal([]byte(l), &m)
			if m.Request.Subtype != "set_permission_mode" {
				return m
			}
			switch os.Getenv("FAKE_SETMODE") {
			case "silent":
			case "fail":
				out.WriteString(strings.Replace(refusal, `"request_id":"x"`, fmt.Sprintf(`"request_id":%q`, m.RequestID), 1) + "\n")
			default:
				out.WriteString(`{"type":"system","subtype":"status","status":null}` + "\n")
				out.WriteString(`{"type":"control_response","response":{"subtype":"success","request_id":"stray"}}` + "\n")
				fmt.Fprintf(out, `{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{}}}`+"\n", m.RequestID)
			}
		}
	}
	for n := 0; ; {
		if m := next(); m.Type != "user" {
			continue // a stray interrupt between turns
		}
		kind := plan[min(n, len(plan)-1)]
		n++
		switch kind {
		case "t1":
			out.WriteString(turns[0])
		case "t2":
			out.WriteString(turns[1])
		case "die":
			out.WriteString(strings.Join(strings.SplitAfterN(turns[0], "\n", 6)[:5], ""))
			fmt.Fprint(os.Stderr, "boom")
			os.Exit(3)
		case "slow", "ignore":
			out.WriteString(intHead)
			for {
				if m := next(); kind == "slow" && m.Request.Subtype == "interrupt" {
					out.WriteString(intTail)
					break
				}
			}
		}
	}
}

const fixSID = "be6e4af9-1eaf-4869-870e-f278f0bcb6fa"

type fakeRun struct {
	s     backend.WarmSession
	stdin string
}

// startFake starts a warm session on the fake; env adds K=V entries.
func startFake(t *testing.T, turns string, env ...string) *fakeRun {
	t.Helper()
	bin := t.TempDir()
	if err := os.Symlink(os.Args[0], filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	fix, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRun{stdin: filepath.Join(t.TempDir(), "stdin")}
	env = append([]string{"PATH=" + bin, "CLAUDE_FAKE_WARM=1", "FAKE_FIXDIR=" + fix, "FAKE_TURNS=" + turns,
		"FAKE_STDIN=" + r.stdin}, env...)
	s, err := New().Warm(context.Background(), backend.WarmRequest{
		Request: backend.Request{Mode: "manual", SessionID: sid}, Cwd: t.TempDir(), Env: env})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	r.s = s
	return r
}

func (r *fakeRun) stdinLines() []string {
	b, _ := os.ReadFile(r.stdin)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// collect drains a turn's channel.
func collect(t *testing.T, ch <-chan event.Event) []event.Event {
	t.Helper()
	var evs []event.Event
	timeout := time.After(10 * time.Second)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return evs
			}
			evs = append(evs, e)
		case <-timeout:
			t.Fatalf("turn did not end; events so far %v", evs)
		}
	}
}

func terminal(evs []event.Event) event.Event {
	var term event.Event
	for _, e := range evs {
		switch e.(type) {
		case event.Done, event.Error:
			if term != nil {
				panic("two terminal events")
			}
			term = e
		}
	}
	return term
}

func turnOK(t *testing.T, s backend.WarmSession, prompt string) []event.Event {
	t.Helper()
	ch, err := s.Turn(context.Background(), backend.TurnRequest{Prompt: prompt})
	if err != nil {
		t.Fatal(err)
	}
	return collect(t, ch)
}

func waitDone(t *testing.T, s backend.WarmSession) {
	t.Helper()
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("session did not end")
	}
}

func TestSessionTwoTurns(t *testing.T) {
	r := startFake(t, "t1,t2")
	if r.s.SessionID() != sid || r.s.PID() <= 0 {
		t.Fatalf("id %q pid %d", r.s.SessionID(), r.s.PID())
	}
	evs := turnOK(t, r.s, "remember plum")
	if s, ok := evs[0].(event.Session); !ok || s.ID != fixSID {
		t.Fatalf("first %#v", evs[0])
	}
	if _, ok := terminal(evs).(event.Done); !ok || textOf(evs) != "Got it: plum." {
		t.Fatalf("turn 1: %q %#v", textOf(evs), terminal(evs))
	}
	evs = turnOK(t, r.s, "which word?")
	if _, ok := terminal(evs).(event.Done); !ok || textOf(evs) != "Plum" {
		t.Fatalf("turn 2: %q %#v", textOf(evs), terminal(evs))
	}
	lines := r.stdinLines()
	if len(lines) != 2 || !strings.Contains(lines[0], `"content":"remember plum"`) || !strings.Contains(lines[1], `"content":"which word?"`) {
		t.Fatalf("stdin %v", lines)
	}
	if err := r.s.Close(); err != nil {
		t.Fatalf("close of a healthy session: %v", err)
	}
	waitDone(t, r.s)
	if _, err := r.s.Turn(context.Background(), backend.TurnRequest{Prompt: "x"}); err == nil {
		t.Fatal("turn after close")
	}
}

func TestSessionInterrupt(t *testing.T) {
	r := startFake(t, "slow,t1")
	ch, err := r.s.Turn(context.Background(), backend.TurnRequest{Prompt: "long"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.s.Interrupt(); err != nil { // right away: still ordered after the turn line
		t.Fatal(err)
	}
	evs := collect(t, ch)
	if e, ok := terminal(evs).(event.Error); !ok || e.Kind != event.ErrInterrupted {
		t.Fatalf("terminal %#v", terminal(evs))
	}
	lines := r.stdinLines()
	if len(lines) != 2 || !strings.Contains(lines[0], `"long"`) || !strings.Contains(lines[1], `"subtype":"interrupt"`) {
		t.Fatalf("stdin %v", lines)
	}
	if evs := turnOK(t, r.s, "again"); textOf(evs) != "Got it: plum." {
		t.Fatalf("after interrupt %q", textOf(evs))
	}
}

func TestSessionSetMode(t *testing.T) {
	r := startFake(t, "t1")
	if err := r.s.SetMode(context.Background(), "plan"); err != nil {
		t.Fatal(err)
	}
	// the stray response and the status line are not part of the turn
	if evs := turnOK(t, r.s, "x"); textOf(evs) != "Got it: plum." {
		t.Fatalf("turn %q", textOf(evs))
	}
	lines := r.stdinLines()
	if !strings.Contains(lines[0], `"subtype":"set_permission_mode"`) || !strings.Contains(lines[0], `"mode":"plan"`) {
		t.Fatalf("stdin %v", lines)
	}
	if err := r.s.SetMode(context.Background(), "yolo"); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

// A refused or unconfirmed change ends the session at once, so a new one can
// take over the conversation.
func TestSessionSetModeRefused(t *testing.T) {
	r := startFake(t, "t1", "FAKE_SETMODE=fail")
	err := r.s.SetMode(context.Background(), "bypassPermissions")
	if err == nil || !strings.Contains(err.Error(), "backend refused") || !strings.Contains(err.Error(), "(bypass_not_launched)") {
		t.Fatalf("err %v", err)
	}
	waitDone(t, r.s)
	var ee *backend.ExitError
	if err := r.s.Close(); !errors.As(err, &ee) {
		t.Fatalf("close %v", err)
	}
}

func TestSessionSetModeUnconfirmed(t *testing.T) {
	r := startFake(t, "t1", "FAKE_SETMODE=silent")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := r.s.SetMode(ctx, "plan"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	waitDone(t, r.s)
}

func TestSessionDiesMidTurn(t *testing.T) {
	r := startFake(t, "die")
	evs := turnOK(t, r.s, "x")
	if terminal(evs) != nil {
		t.Fatalf("terminal event from a dead process: %#v", terminal(evs))
	}
	var ee *backend.ExitError
	if err := r.s.Close(); !errors.As(err, &ee) || ee.Code != 3 || ee.Stderr != "boom" {
		t.Fatalf("close %v", err)
	}
}

// Cancelling a turn's context abandons it: the process is killed.
func TestSessionTurnAbandoned(t *testing.T) {
	r := startFake(t, "ignore")
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := r.s.Turn(ctx, backend.TurnRequest{Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if e := <-ch; e == nil {
		t.Fatal("no event")
	}
	r.s.Interrupt() // ignored by the fake
	cancel()
	if evs := collect(t, ch); terminal(evs) != nil {
		t.Fatalf("terminal %#v", terminal(evs))
	}
	waitDone(t, r.s)
	var ee *backend.ExitError
	if err := r.s.Close(); !errors.As(err, &ee) || ee.Code != -1 {
		t.Fatalf("close %v", err)
	}
}

func TestSessionSpawnFails(t *testing.T) {
	_, err := New().Warm(context.Background(), backend.WarmRequest{
		Request: backend.Request{Mode: "manual", SessionID: sid}, Cwd: t.TempDir(), Env: []string{"PATH=" + t.TempDir()}})
	if err == nil || !strings.Contains(err.Error(), "not found in the client's PATH") {
		t.Fatalf("err %v", err)
	}
}

func TestValidSessionID(t *testing.T) {
	for id, want := range map[string]bool{
		sid: true, strings.ToUpper(sid): true, "": false, "../../etc/passwd": false,
		"--dangerously-skip-permissions": false, sid + "\n": false,
	} {
		if got := New().ValidSessionID(id); got != want {
			t.Errorf("%q: %v", id, got)
		}
	}
}

// A turn answered before its line was fully written (the process does not
// read stdin) kills the session after writeGrace; the broken session ends at
// once for its owner and refuses the next turn before sending anything.
func TestSessionHalfWrittenLineBreaksSession(t *testing.T) {
	r := startFake(t, "t1", "FAKE_NOREAD=1")
	evs := turnOK(t, r.s, strings.Repeat("a", 1<<20)) // far more than a pipe holds
	if _, ok := terminal(evs).(event.Done); !ok {
		t.Fatalf("terminal %#v", terminal(evs))
	}
	select {
	case <-r.s.Done():
	default:
		t.Fatal("a killed session is not done when its turn ends")
	}
	if _, err := r.s.Turn(context.Background(), backend.TurnRequest{Prompt: "x"}); err == nil {
		t.Fatal("turn accepted on a broken session")
	}
	var ee *backend.ExitError
	if err := r.s.Close(); !errors.As(err, &ee) {
		t.Fatalf("close %v", err)
	}
}

// Kill ends even an idle, healthy session at once (no grace period: this
// fake would otherwise outlive the end of its stdin).
func TestSessionKill(t *testing.T) {
	r := startFake(t, "t1", "FAKE_EOF=hang")
	turnOK(t, r.s, "x")
	r.s.Kill()
	select {
	case <-r.s.Done():
	case <-time.After(time.Second):
		t.Fatal("not killed at once")
	}
	if _, err := r.s.Turn(context.Background(), backend.TurnRequest{Prompt: "y"}); err == nil {
		t.Fatal("turn accepted after kill")
	}
	var ee *backend.ExitError
	if err := r.s.Close(); !errors.As(err, &ee) || ee.Code != -1 {
		t.Fatalf("close %v", err)
	}
}

// A killed session whose stdout is still held open (a grandchild that left
// the process group) ends its turn within killReadGrace instead of waiting
// for an EOF that never comes; Close returns too.
func TestSessionKilledWithStdoutHeldEnds(t *testing.T) {
	holder := filepath.Join(t.TempDir(), "holder")
	r := startFake(t, "ignore", "FAKE_HOLDER="+holder)
	t.Cleanup(func() {
		if b, err := os.ReadFile(holder); err == nil {
			if pid, err := strconv.Atoi(string(b)); err == nil {
				syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := r.s.Turn(ctx, backend.TurnRequest{Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if e := <-ch; e == nil {
		t.Fatal("no event")
	}
	start := time.Now()
	cancel() // kills the process; the holder keeps stdout open
	ended := make(chan struct{})
	go func() {
		for range ch {
		}
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("turn still reading stdout 5 s after the kill")
	}
	if d := time.Since(start); d > killReadGrace+time.Second {
		t.Fatalf("turn ended %v after the kill", d)
	}
	closed := make(chan struct{})
	go func() { r.s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close blocked")
	}
}
