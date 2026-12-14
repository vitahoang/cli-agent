//go:build !windows

package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	_ "github.com/vitahoang/cli-agent/internal/backend/claude"
	"github.com/vitahoang/cli-agent/internal/event"
)

// TestMain lets the test binary double as a warm `claude`: when
// CLI_AGENT_FAKE_WARM is set it speaks stream-json on stdin/stdout instead of
// running tests.
//
// Env of the fake:
//
//	FAKE_SPAWN_LOG  one JSON line {argv,pid,mark} appended per spawn (mark: $FAKE_MARK)
//	FAKE_STDIN_LOG  every stdin line appended as received
//	FAKE_STARTUP    sleep this long before reading stdin
//	FAKE_SETMODE    how set_permission_mode is answered (after a noise line and a
//	                stray control_response for another id): "" success;
//	                "fail:<m1>|<m2>" an error response for those modes (the real
//	                CLI's shape); "silent" no response at all
//	FAKE_WARM_TURNS per-spawn plans separated by ';' (the last repeats), each a
//	                comma list of per-turn behaviours (the last repeats):
//	                t1, t2   replay turn 1/2 of warm_two_turns.jsonl
//	                slow     interrupt fixture head; on an interrupt control, its tail
//	                ignore   interrupt fixture head, then never ends the turn
//	                die      half a turn, "boom" on stderr, exit 3
//	                unknown  error.jsonl (unknown session result)
//	                exitunknown  (first item of a plan only) at start-up, before
//	                         reading stdin: error.jsonl, then exit 1 (a bad --resume)
//	                big      like slow, but the head carries ~4 MB of text deltas
//	                noisy    "old-noise" on stderr, then t1
func TestMain(m *testing.M) {
	if os.Getenv("CLI_AGENT_FAKE_WARM") != "" {
		fakeWarm()
		return
	}
	os.Exit(m.Run())
}

const fixRel = "../backend/claude/testdata/"

// fixDir is absolute in the fake (it runs in the request's cwd).
func fixDir() string {
	if d := os.Getenv("FAKE_FIXDIR"); d != "" {
		return d + "/"
	}
	return fixRel
}

func appendLine(path, line string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	f.WriteString(line)
	f.Close()
}

func countLines(path string) int {
	b, _ := os.ReadFile(path)
	return strings.Count(string(b), "\n")
}

func pick(list, sep string, n int) string {
	items := strings.Split(list, sep)
	if n >= len(items) {
		n = len(items) - 1
	}
	return items[n]
}

// chunks splits a fixture after every result line.
func chunks(name string) []string {
	b, err := os.ReadFile(fixDir() + name)
	if err != nil {
		panic(err)
	}
	var out []string
	var cur strings.Builder
	for _, l := range strings.SplitAfter(string(b), "\n") {
		cur.WriteString(l)
		if strings.Contains(l, `"type":"result"`) {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	return out
}

// splitAt splits a fixture before its first line containing marker.
func splitAt(name, marker string) (string, string) {
	b, err := os.ReadFile(fixDir() + name)
	if err != nil {
		panic(err)
	}
	s := string(b)
	i := strings.Index(s, marker)
	i = strings.LastIndex(s[:i], "\n") + 1
	return s[:i], s[i:]
}

type ctlMsg struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
	Request   struct {
		Subtype string `json:"subtype"`
		Mode    string `json:"mode"`
	} `json:"request"`
}

func fakeWarm() {
	spawnLog := os.Getenv("FAKE_SPAWN_LOG")
	n := countLines(spawnLog)
	b, _ := json.Marshal(map[string]any{"argv": os.Args, "pid": os.Getpid(), "mark": os.Getenv("FAKE_MARK")})
	appendLine(spawnLog, string(b)+"\n")
	plan := strings.Split(pick(os.Getenv("FAKE_WARM_TURNS"), ";", n), ",")
	if plan[0] == "exitunknown" {
		b, _ := os.ReadFile(fixDir() + "error.jsonl")
		os.Stdout.Write(b)
		os.Exit(1)
	}
	if d, err := time.ParseDuration(os.Getenv("FAKE_STARTUP")); err == nil {
		time.Sleep(d)
	}
	twoTurns := chunks("warm_two_turns.jsonl")
	intHead, intTail := splitAt("warm_interrupt.jsonl", `"type":"control_response"`)

	lines := make(chan string)
	go func() {
		r := bufio.NewReader(os.Stdin)
		for {
			l, err := r.ReadString('\n')
			if l != "" {
				appendLine(os.Getenv("FAKE_STDIN_LOG"), l)
				lines <- l
			}
			if err != nil {
				close(lines)
				return
			}
		}
	}()
	out := os.Stdout
	// next returns the next stdin line, answering mode changes; ok=false at EOF.
	next := func() (ctlMsg, bool) {
		for l := range lines {
			var m ctlMsg
			_ = json.Unmarshal([]byte(l), &m)
			if m.Type == "control_request" && m.Request.Subtype == "set_permission_mode" {
				setMode := os.Getenv("FAKE_SETMODE")
				if setMode == "silent" {
					continue
				}
				out.WriteString(`{"type":"system","subtype":"status","status":null}` + "\n")
				out.WriteString(`{"type":"control_response","response":{"subtype":"error","request_id":"stray","error":"stray"}}` + "\n")
				failing := strings.Split(strings.TrimPrefix(setMode, "fail:"), "|")
				if strings.HasPrefix(setMode, "fail:") && slices.Contains(failing, m.Request.Mode) {
					fmt.Fprintf(out, `{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"Cannot set permission mode to %s because the session was not launched with --dangerously-skip-permissions","error_code":"bypass_not_launched"}}`+"\n",
						m.RequestID, m.Request.Mode)
					continue
				}
				fmt.Fprintf(out, `{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"mode":%q}}}`+"\n",
					m.RequestID, m.Request.Mode)
				continue
			}
			return m, true
		}
		return ctlMsg{}, false
	}
	turn := 0
	for {
		m, ok := next()
		if !ok {
			os.Exit(0)
		}
		if m.Type != "user" {
			continue // a stray interrupt between turns
		}
		switch kind := pick(strings.Join(plan, ","), ",", turn); kind {
		case "t1":
			out.WriteString(twoTurns[0])
		case "t2":
			out.WriteString(twoTurns[1])
		case "unknown":
			b, _ := os.ReadFile(fixDir() + "error.jsonl")
			out.Write(b)
		case "noisy":
			fmt.Fprint(os.Stderr, "old-noise")
			out.WriteString(twoTurns[0])
		case "die":
			head := strings.SplitAfterN(twoTurns[0], "\n", 6)
			out.WriteString(strings.Join(head[:5], ""))
			fmt.Fprint(os.Stderr, "boom")
			os.Exit(3)
		case "slow", "ignore", "big":
			out.WriteString(intHead)
			if kind == "big" {
				delta := `{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"` +
					strings.Repeat("x", 1024) + `"}}}` + "\n"
				out.WriteString(strings.Repeat(delta, 4096))
			}
			for {
				m, ok := next()
				if !ok {
					os.Exit(0)
				}
				if kind != "ignore" && m.Type == "control_request" && m.Request.Subtype == "interrupt" {
					out.WriteString(intTail)
					break
				}
			}
		default:
			fmt.Fprintln(os.Stderr, "fake: unknown turn kind", kind)
			os.Exit(97)
		}
		turn++
	}
}

// ---- harness ----

type harness struct {
	t                  *testing.T
	sock               string
	spawnLog, stdinLog string
	mgr                *Manager
	cancel             context.CancelFunc
	served             chan error
	cwd, bin           string
}

type hopt func(*Options)

func newHarness(t *testing.T, turns string, opts ...hopt) *harness {
	t.Helper()
	h := &harness{t: t}
	bin := t.TempDir()
	h.bin = bin
	if err := os.Symlink(os.Args[0], filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("CLI_AGENT_FAKE_WARM", "1")
	abs, err := filepath.Abs(fixRel)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_FIXDIR", abs)
	t.Setenv("FAKE_WARM_TURNS", turns)
	logs := t.TempDir()
	h.spawnLog, h.stdinLog = filepath.Join(logs, "spawn"), filepath.Join(logs, "stdin")
	t.Setenv("FAKE_SPAWN_LOG", h.spawnLog)
	t.Setenv("FAKE_STDIN_LOG", h.stdinLog)
	h.cwd = t.TempDir()
	h.sock = filepath.Join(shortDir(t), "d.sock")
	ln, err := Listen(h.sock)
	if err != nil {
		t.Fatal(err)
	}
	o := Options{InterruptTimeout: 2 * time.Second}
	for _, f := range opts {
		f(&o)
	}
	h.mgr = NewManager(o)
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.served = make(chan error, 1)
	go func() { h.served <- Serve(ctx, ln, h.mgr) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-h.served:
		case <-time.After(10 * time.Second):
			t.Error("Serve did not return")
		}
	})
	return h
}

func (h *harness) req(op string) Request {
	return Request{V: Version, Op: op, Key: "k1-claude", Backend: "claude", Mode: "manual",
		SessionID: "11111111-1111-4111-8111-111111111111", Cwd: h.cwd}
}

func (h *harness) ask(prompt string) Request {
	r := h.req(OpAsk)
	r.Prompt = prompt
	return r
}

// conn sends req and returns a reader for the reply.
func (h *harness) conn(req Request) (net.Conn, *bufio.Reader) {
	h.t.Helper()
	c, err := net.Dial("unix", h.sock)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { c.Close() })
	// The server answers a forbidden peer without reading the request and
	// closes, so this write can hit a closed socket (EPIPE/ECONNRESET, or
	// ENOTCONN on macOS); the reply is still readable then.
	if err := WriteRequest(c, req); err != nil && !errors.Is(err, syscall.EPIPE) && !errors.Is(err, syscall.ECONNRESET) && !errors.Is(err, syscall.ENOTCONN) {
		h.t.Fatal(err)
	}
	return c, bufio.NewReader(c)
}

// do sends req and collects the events and the end frame.
func (h *harness) do(req Request) ([]event.Event, End) {
	h.t.Helper()
	c, r := h.conn(req)
	defer c.Close()
	return h.collect(r)
}

func (h *harness) collect(r *bufio.Reader) ([]event.Event, End) {
	h.t.Helper()
	var evs []event.Event
	for {
		f, err := ReadFrame(r)
		if err != nil {
			h.t.Fatalf("reading frame: %v (events so far %v)", err, evs)
		}
		switch {
		case f.Accepted:
			if len(evs) > 0 {
				h.t.Fatalf("accepted after events %v", evs)
			}
		case f.Event != nil:
			e, err := DecodeEvent(*f.Event)
			if err != nil {
				h.t.Fatal(err)
			}
			evs = append(evs, e)
		case f.End != nil:
			return evs, *f.End
		}
	}
}

func (h *harness) spawns() int { return countLines(h.spawnLog) }

func (h *harness) stdinLines() []string {
	b, _ := os.ReadFile(h.stdinLog)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (h *harness) stdinHas(substr string) bool {
	for _, l := range h.stdinLines() {
		if strings.Contains(l, substr) {
			return true
		}
	}
	return false
}

func (h *harness) status() []ProcInfo {
	h.t.Helper()
	c, r := h.conn(Request{V: Version, Op: OpStatus})
	defer c.Close()
	var procs []ProcInfo
	for {
		f, err := ReadFrame(r)
		if err != nil {
			h.t.Fatal(err)
		}
		if f.Status != nil {
			procs = f.Status.Processes
		}
		if f.End != nil {
			return procs
		}
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func texts(evs []event.Event) string {
	var sb strings.Builder
	for _, e := range evs {
		if t, ok := e.(event.Text); ok {
			sb.WriteString(t.S)
		}
	}
	return sb.String()
}

func last(evs []event.Event) event.Event {
	if len(evs) == 0 {
		return nil
	}
	return evs[len(evs)-1]
}

// plain is a registered backend without a warm protocol.
type plain struct{ backend.Backend }

func (plain) Name() string { return "plainfake" }
