//go:build !windows

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/daemon"
	"github.com/vitahoang/cli-agent/internal/envtab"
	"github.com/vitahoang/cli-agent/internal/session"
)

// fixture session id reported by warm_two_turns.jsonl
const fixSID = "be6e4af9-1eaf-4869-870e-f278f0bcb6fa"

type warmEnv struct {
	*sessEnv
	sigs               chan os.Signal
	sock, cfg          string
	spawnLog, stdinLog string
	noDaemon           string
}

// newWarmEnv sets up a fake warm `claude` on PATH and a private daemon
// socket; the daemon is auto-spawned from the test binary itself.
func newWarmEnv(t *testing.T, turns string) *warmEnv {
	t.Helper()
	w := &warmEnv{sessEnv: newSessEnv(t)}
	bin := t.TempDir()
	if err := os.Symlink(os.Args[0], filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("CLI_AGENT_FAKE_WARM", "1")
	abs, _ := filepath.Abs(fixDir)
	t.Setenv("FAKE_FIXDIR", abs)
	t.Setenv("FAKE_WARM_TURNS", turns)
	logs := t.TempDir()
	w.spawnLog, w.stdinLog = filepath.Join(logs, "spawn"), filepath.Join(logs, "stdin")
	t.Setenv("FAKE_SPAWN_LOG", w.spawnLog)
	t.Setenv("FAKE_STDIN_LOG", w.stdinLog)
	rt, err := os.MkdirTemp("", "ca")
	if err != nil {
		t.Fatal(err)
	}
	w.sock = filepath.Join(rt, "cli-agent", "daemon.sock")
	w.cfg = filepath.Join(w.home, "cfg.toml")
	w.sigs = make(chan os.Signal, 2)
	w.env.Signals = w.sigs

	w.env.Getenv = func(k string) string {
		switch k {
		case "HOME":
			return w.home
		case "XDG_STATE_HOME":
			return w.state
		case "XDG_RUNTIME_DIR":
			return rt
		case "CLI_AGENT_CONFIG":
			return w.cfg
		case "CLI_AGENT_NO_DAEMON":
			return w.noDaemon
		}
		return ""
	}
	t.Cleanup(func() {
		_ = daemon.Client{Socket: w.sock}.Stop()
		for i := 0; i < 200; i++ { // wait for the daemon to remove its socket
			if _, err := os.Stat(w.sock); err != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		os.RemoveAll(rt)
	})
	return w
}

// key is the conversation's key in the default (main) scope.
func (w *warmEnv) key() string { return session.MainKey("claude") }

func (w *warmEnv) spawns() []fakeCall {
	b, _ := os.ReadFile(w.spawnLog)
	var out []fakeCall
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l == "" {
			continue
		}
		var c fakeCall
		if err := json.Unmarshal([]byte(l), &c); err != nil {
			panic(err)
		}
		out = append(out, c)
	}
	return out
}

func (w *warmEnv) stdinHas(s string) bool {
	b, _ := os.ReadFile(w.stdinLog)
	return strings.Contains(string(b), s)
}

func (w *warmEnv) pending() (string, bool) {
	id, ok, _ := w.store().Get(w.key() + ".pending")
	return id, ok
}

func TestAskViaDaemonReusesWarmProcess(t *testing.T) {
	w := newWarmEnv(t, "t1,t2")
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if !strings.Contains(w.out.String(), "Got it: plum.") {
		t.Fatalf("out=%q", w.out.String())
	}
	if id, ok, _ := w.store().Get(w.key()); !ok || id != fixSID {
		t.Fatalf("stored %q %v", id, ok)
	}
	if rc := w.run("ask", "--mode", "manual", "--", "two"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if !strings.Contains(w.out.String(), "Plum") {
		t.Fatalf("out=%q", w.out.String())
	}
	sp := w.spawns()
	if len(sp) != 1 {
		t.Fatalf("spawns=%d, want 1", len(sp))
	}
	if !uuidRe.MatchString(argAfter(sp[0].Argv, "--session-id")) {
		t.Fatalf("first spawn should preset a uuid: %v", sp[0].Argv)
	}
}

func TestWarmThenAskUsesPendingID(t *testing.T) {
	w := newWarmEnv(t, "t1")
	if rc := w.run("warm", "--mode", "manual"); rc != 0 || w.out.String() != "" || w.err.String() != "" {
		t.Fatalf("rc=%d out=%q err=%q", rc, w.out.String(), w.err.String())
	}
	pend, ok := w.pending()
	if !ok || !uuidRe.MatchString(pend) {
		t.Fatalf("pending %q %v", pend, ok)
	}
	if _, ok, _ := w.store().Get(w.key()); ok {
		t.Fatal("warm must not store a session id")
	}
	if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	sp := w.spawns()
	if len(sp) != 1 || argAfter(sp[0].Argv, "--session-id") != pend {
		t.Fatalf("spawns=%v want one with id %s", sp, pend)
	}
	if _, ok := w.pending(); ok {
		t.Fatal("pending should be promoted away")
	}
	if id, ok, _ := w.store().Get(w.key()); !ok || id != fixSID {
		t.Fatalf("stored %q %v", id, ok)
	}
}

func TestAskFallsBackColdWhenDaemonUnavailable(t *testing.T) {
	a := newAskEnv(t) // cold fake claude
	rt := t.TempDir()
	if err := os.Chmod(rt, 0o500); err != nil { // cannot create rt/cli-agent
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(rt, 0o700) })
	if f, err := os.Create(filepath.Join(rt, "probe")); err == nil {
		f.Close()
		t.Skip("directory permissions not enforced (root?)")
	}
	base := a.env.Getenv
	a.env.Getenv = func(k string) string {
		switch k {
		case "CLI_AGENT_NO_DAEMON":
			return ""
		case "XDG_RUNTIME_DIR":
			return rt
		}
		return base(k)
	}
	if rc := a.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, a.err.String())
	}
	if !strings.Contains(a.err.String(), "(warm session unavailable: ") {
		t.Fatalf("stderr=%q", a.err.String())
	}
	if strings.Count(a.err.String(), "\n") != 1 {
		t.Fatalf("want one notice line, stderr=%q", a.err.String())
	}
	if len(a.calls(t)) != 1 || a.out.Len() == 0 {
		t.Fatalf("cold run missing: calls=%d out=%q", len(a.calls(t)), a.out.String())
	}
}

const oldID = "11111111-2222-4333-8444-555555555555"

func TestAskViaDaemonUnknownSessionRetriesOnce(t *testing.T) {
	w := newWarmEnv(t, "unknown;t1")
	w.store().Put(w.key(), oldID)
	if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s out=%s", rc, w.err.String(), w.out.String())
	}
	if !strings.Contains(w.out.String(), "previous conversation unavailable") || !strings.Contains(w.out.String(), "Got it: plum.") {
		t.Fatalf("out=%q", w.out.String())
	}
	sp := w.spawns()
	if len(sp) != 2 || argAfter(sp[0].Argv, "--resume") != oldID || !uuidRe.MatchString(argAfter(sp[1].Argv, "--session-id")) {
		t.Fatalf("spawns=%v", sp)
	}
	if id, _, _ := w.store().Get(w.key()); id != fixSID {
		t.Fatalf("stored %q", id)
	}
}

// runningOutside starts a slow turn on the conversation from a raw daemon
// client (as another shell would) and waits until the backend got it.
func (w *warmEnv) runningOutside(t *testing.T) (cl daemon.Client, done func()) {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("FAKE_READY", ready)
	if rc := w.run("warm", "--mode", "manual"); rc != 0 {
		t.Fatalf("warm rc=%d err=%s", rc, w.err.String())
	}
	pend, _ := w.pending()
	cl = daemon.Client{Socket: w.sock}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		cl.Ask(context.Background(), daemon.Request{V: daemon.Version, Op: daemon.OpAsk, Key: w.key(), Backend: "claude",
			Mode: "manual", SessionID: pend, Cwd: w.home, Prompt: "long", Env: os.Environ(), Settings: w.settings()}, daemon.AskHandler{})
	}()
	for i := 0; i < 500; i++ {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cl, wg.Wait
}

// settings is the main session's hook settings file, as ask sends it (so a
// raw request reaches the same warm process).
func (w *warmEnv) settings() string {
	return filepath.Join(w.state, "cli-agent", "env", envtab.SettingsName)
}

// queuedN waits until n asks wait in the daemon's queue for the running turn.
func (w *warmEnv) queuedN(t *testing.T, cl daemon.Client, n int) {
	t.Helper()
	eventuallyT(t, fmt.Sprintf("%d queued ask(s)", n), func() bool {
		st, _ := cl.Status()
		return len(st) == 1 && st[0].Busy && st[0].Queued == n
	})
}

// The daemon's queue (the safety net behind the conversation lock): an ask
// arriving while a turn from a client without the lock runs is queued, waits
// past the accept timeout without being taken for a wedged daemon, and then
// runs on the same process.
func TestAskQueuedInDaemon(t *testing.T) {
	w := newWarmEnv(t, "slow,t1")
	acceptTimeout = 200 * time.Millisecond
	t.Cleanup(func() { acceptTimeout = daemon.DefaultAcceptTimeout })
	cl, done := w.runningOutside(t)
	b := w.bg("ask", "--mode", "manual", "--", "second")
	w.queuedN(t, cl, 1)
	time.Sleep(2 * acceptTimeout) // queued for longer than the accept timeout
	cl.Interrupt(w.key())
	rc := b.wait(t, "queued ask")
	done()
	if rc != 0 || !strings.Contains(b.out.String(), "Got it: plum.") || strings.Contains(b.err.String(), "unavailable") {
		t.Fatalf("rc=%d out=%q err=%q", rc, b.out.String(), b.err.String())
	}
	if len(w.spawns()) != 1 {
		t.Fatalf("spawns=%d", len(w.spawns()))
	}
}

// Ctrl+C while queued in the daemon leaves the queue (exit 130) without
// touching the running turn; nothing of it reaches the backend.
func TestAskCtrlCWhileQueued(t *testing.T) {
	w := newWarmEnv(t, "slow,t1")
	cl, done := w.runningOutside(t)
	b := w.bg("ask", "--mode", "manual", "--", "second")
	w.queuedN(t, cl, 1)
	b.sigs <- syscall.SIGINT
	if rc := b.wait(t, "queued ask"); rc != 130 {
		t.Fatalf("rc=%d err=%q", rc, b.err.String())
	}
	w.queuedN(t, cl, 0) // left the queue; the turn still runs
	if w.stdinHas(`"subtype":"interrupt"`) || w.stdinHas("second") {
		t.Fatal("the queued Ctrl+C reached the backend")
	}
	cl.Interrupt(w.key())
	done()
	if rc := w.run("ask", "--mode", "manual", "--", "third"); rc != 0 || w.stdinHas("second") {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
}

func TestAskCtrlCInterruptsViaSecondConnection(t *testing.T) {
	w := newWarmEnv(t, "slow")
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("FAKE_READY", ready)
	go func() {
		for i := 0; i < 500; i++ {
			if _, err := os.Stat(ready); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		w.sigs <- syscall.SIGINT
	}()
	start := time.Now()
	if rc := w.run("ask", "--mode", "manual", "--", "long one"); rc != 130 {
		t.Fatalf("rc=%d err=%s out=%s", rc, w.err.String(), w.out.String())
	}
	if time.Since(start) > 8*time.Second {
		t.Fatal("took too long")
	}
	if !w.stdinHas(`"subtype":"interrupt"`) {
		t.Fatal("the backend never got an interrupt control")
	}
	if len(w.spawns()) != 1 {
		t.Fatalf("spawns=%d", len(w.spawns()))
	}
}

func TestAskVersionMismatchStopsAndRestarts(t *testing.T) {
	w := newWarmEnv(t, "t1")
	ln, err := daemon.Listen(w.sock)
	if err != nil {
		t.Fatal(err)
	}
	oldV := "" // no "v": an older daemon than ours
	var mu sync.Mutex
	versions, stops := 0, 0
	go func() { // an "old daemon"
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			mu.Lock()
			if strings.Contains(line, `"op":"stop"`) {
				stops++
				c.Write([]byte(`{"end":{"ok":true}}` + "\n"))
				c.Close()
				ln.Close()
				mu.Unlock()
				return
			}
			if strings.Contains(line, `"op":"ask"`) { // not Ensure's bare connect probe
				versions++
			}
			c.Write([]byte(`{"end":{"ok":false,"reason":"version"` + oldV + `}}` + "\n"))
			c.Close()
			mu.Unlock()
		}
	}()
	if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if versions != 1 || stops != 1 || len(w.spawns()) != 1 || !strings.Contains(w.out.String(), "Got it: plum.") {
		t.Fatalf("versions=%d stops=%d spawns=%d out=%q err=%q", versions, stops, len(w.spawns()), w.out.String(), w.err.String())
	}
}

func TestModelAndNoMCPReachWarmArgv(t *testing.T) {
	w := newWarmEnv(t, "t1")
	os.WriteFile(w.cfg, []byte("[backends.claude]\nmcp = false\nmodel = \"haiku\"\n"), 0o600)
	if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	sp := w.spawns()
	if len(sp) != 1 || !contains(sp[0].Argv, "--model=haiku") || !contains(sp[0].Argv, "--strict-mcp-config") {
		t.Fatalf("argv=%v", sp)
	}
}

func TestModelAndNoMCPReachColdArgv(t *testing.T) {
	a := newAskEnv(t)
	os.WriteFile(a.cfg, []byte("[backends.claude]\nmcp = false\nmodel = \"haiku\"\n"), 0o600)
	if rc := a.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, a.err.String())
	}
	c := a.calls(t)
	if len(c) != 1 || !contains(c[0].Argv, "--model=haiku") || !contains(c[0].Argv, "--strict-mcp-config") {
		t.Fatalf("argv=%v", c)
	}
}

func TestDefaultsHaveNoModelAndMCPOn(t *testing.T) {
	w := newWarmEnv(t, "t1")
	if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if a := w.spawns()[0].Argv; contains(a, "--model") || contains(a, "--strict-mcp-config") {
		t.Fatalf("argv=%v", a)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestDaemonStatusAndStop(t *testing.T) {
	w := newWarmEnv(t, "t1")
	if rc := w.run("daemon", "status"); rc != 0 || !strings.Contains(w.out.String(), "not running") {
		t.Fatalf("rc=%d out=%q", rc, w.out.String())
	}
	if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if rc := w.run("daemon", "status"); rc != 0 ||
		!strings.Contains(w.out.String(), "claude") || !strings.Contains(w.out.String(), "manual") || !strings.Contains(w.out.String(), fixSID) {
		t.Fatalf("rc=%d out=%q err=%q", rc, w.out.String(), w.err.String())
	}
	if rc := w.run("daemon", "stop"); rc != 0 {
		t.Fatalf("stop rc=%d err=%s", rc, w.err.String())
	}
	for i := 0; i < 300; i++ {
		if _, err := os.Stat(w.sock); err != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if rc := w.run("daemon", "status"); rc != 0 || !strings.Contains(w.out.String(), "not running") {
		t.Fatalf("after stop rc=%d out=%q", rc, w.out.String())
	}
}

func TestNoDaemonEnvForcesCold(t *testing.T) {
	a := newAskEnv(t) // NO_DAEMON already forced by newAskEnv
	if rc := a.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, a.err.String())
	}
	if len(a.calls(t)) != 1 || strings.Contains(a.err.String(), "warm session") {
		t.Fatalf("calls=%d err=%q", len(a.calls(t)), a.err.String())
	}
}

func TestResetForgetsPending(t *testing.T) {
	w := newWarmEnv(t, "t1")
	if rc := w.run("warm", "--mode", "manual"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if rc := w.run("reset"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if _, ok := w.pending(); ok {
		t.Fatal("reset left a pending id")
	}
}

func TestAskNewerDaemonFallsBackCold(t *testing.T) {
	w := newWarmEnv(t, "t1")
	t.Setenv("CLI_AGENT_FAKE_WARM", "") // the cold fake
	t.Setenv("CLI_AGENT_FAKE_BACKEND", "1")
	t.Setenv("FAKE_FIXTURES", fixDir+"text.jsonl")
	t.Setenv("FAKE_EXITS", "0")
	ln, err := daemon.Listen(w.sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var mu sync.Mutex
	var ops []string
	go func() { // a newer daemon that also learns "drop"
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			mu.Lock()
			for _, op := range []string{"ask", "stop", "drop"} {
				if strings.Contains(line, `"op":"`+op+`"`) {
					ops = append(ops, op)
				}
			}
			mu.Unlock()
			fmt.Fprintf(c, `{"end":{"ok":false,"reason":"version","v":%d}}`+"\n", daemon.Version+1)
			c.Close()
		}
	}()
	if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(ops, ",") != "ask,drop" || len(w.spawns()) != 0 || w.out.Len() == 0 ||
		!strings.Contains(w.err.String(), "(warm session unavailable: ") {
		t.Fatalf("ops=%v spawns=%d out=%q err=%q", ops, len(w.spawns()), w.out.String(), w.err.String())
	}
}

func TestAskNoFallbackAfterEventsStreamed(t *testing.T) {
	w := newWarmEnv(t, "die") // half a turn, then the process dies
	rc := w.run("ask", "--mode", "manual", "--", "hi")
	if rc != 1 || strings.Contains(w.err.String(), "warm session unavailable") || !strings.Contains(w.out.String(), "exited with status 3") {
		t.Fatalf("rc=%d out=%q err=%q", rc, w.out.String(), w.err.String())
	}
	if len(w.spawns()) != 1 {
		t.Fatalf("spawns=%d", len(w.spawns()))
	}
}

func TestDangerousModeRefusedBeforeDaemon(t *testing.T) {
	w := newWarmEnv(t, "t1")
	for _, args := range [][]string{{"ask", "--mode", "bypassPermissions", "--", "hi"}, {"warm", "--mode", "bypassPermissions"}} {
		if rc := w.run(args...); rc != 2 || !strings.Contains(w.err.String(), "dangerous") {
			t.Fatalf("%v: rc=%d err=%q", args, rc, w.err.String())
		}
	}
	if _, err := os.Stat(w.sock); err == nil {
		t.Fatal("the daemon was contacted/started")
	}
}

// useFakeDaemon points a cold-path askEnv at a socket served by handle: it is
// called once per connection with the request line, and must close c.
func useFakeDaemon(t *testing.T, a *askEnv, handle func(line string, c net.Conn)) {
	t.Helper()
	rt, err := os.MkdirTemp("", "ca")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(rt) })
	sock := filepath.Join(rt, "cli-agent", "daemon.sock")
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := daemon.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				line, _ := bufio.NewReader(c).ReadString('\n')
				handle(line, c)
			}()
		}
	}()
	base := a.env.Getenv
	a.env.Getenv = func(k string) string {
		switch k {
		case "CLI_AGENT_NO_DAEMON":
			return ""
		case "XDG_RUNTIME_DIR":
			return rt
		}
		return base(k)
	}
}

func TestAskFallsBackColdWhenDaemonNeverAccepts(t *testing.T) {
	acceptTimeout = 100 * time.Millisecond
	t.Cleanup(func() { acceptTimeout = daemon.DefaultAcceptTimeout })
	a := newAskEnv(t)
	useFakeDaemon(t, a, func(line string, c net.Conn) {
		defer c.Close()
		if strings.Contains(line, `"op":"ask"`) {
			time.Sleep(10 * time.Second) // accepts the connection, says nothing
			return
		}
		c.Write([]byte(`{"end":{"ok":true}}` + "\n")) // drop etc.
	})
	start := time.Now()
	if rc := a.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, a.err.String())
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("waited %v for the accepted frame", d)
	}
	if !strings.Contains(a.err.String(), "(warm session unavailable: ") || len(a.calls(t)) != 1 || a.out.Len() == 0 {
		t.Fatalf("stderr=%q calls=%d out=%q", a.err.String(), len(a.calls(t)), a.out.String())
	}
}

func TestAskModeChangeFailedExits1WithoutColdRun(t *testing.T) {
	a := newAskEnv(t)
	useFakeDaemon(t, a, func(line string, c net.Conn) {
		defer c.Close()
		if strings.Contains(line, `"op":"ask"`) {
			c.Write([]byte(`{"accepted":true}` + "\n" +
				`{"end":{"ok":false,"reason":"mode_change_failed: Cannot set permission mode; restart failed: boom"}}` + "\n"))
			return
		}
		c.Write([]byte(`{"end":{"ok":true}}` + "\n"))
	})
	if rc := a.run("ask", "--mode", "manual", "--", "hi"); rc != 1 {
		t.Fatalf("rc=%d err=%s", rc, a.err.String())
	}
	if !strings.Contains(a.err.String(), `could not apply mode "manual"`) || strings.Contains(a.err.String(), "warm session unavailable") {
		t.Fatalf("stderr=%q", a.err.String())
	}
	if len(a.calls(t)) != 0 {
		t.Fatalf("ran cold: %v", a.calls(t))
	}
}

func TestAskInternalBeforeTurnFallsBackCold(t *testing.T) {
	a := newAskEnv(t)
	useFakeDaemon(t, a, func(line string, c net.Conn) {
		defer c.Close()
		if strings.Contains(line, `"op":"ask"`) {
			c.Write([]byte(`{"accepted":true}` + "\n" + `{"end":{"ok":false,"reason":"internal"}}` + "\n"))
			return
		}
		c.Write([]byte(`{"end":{"ok":true}}` + "\n"))
	})
	if rc := a.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, a.err.String())
	}
	if !strings.Contains(a.err.String(), "(warm session unavailable: internal)") || len(a.calls(t)) != 1 {
		t.Fatalf("stderr=%q calls=%d", a.err.String(), len(a.calls(t)))
	}
}

func (w *warmEnv) marks() []string {
	b, _ := os.ReadFile(w.spawnLog)
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l == "" {
			continue
		}
		var m struct {
			Mark string `json:"mark"`
		}
		_ = json.Unmarshal([]byte(l), &m)
		out = append(out, m.Mark)
	}
	return out
}

// startDaemonWithoutMark starts the daemon before the marker is set, so a
// marker seen by the backend can only have come from the request.
func (w *warmEnv) startDaemonWithoutMark(t *testing.T) {
	t.Helper()
	if err := daemon.Ensure(context.Background(), w.sock, func() error { return spawnDaemon(w.env) }); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_MARK", "from-client-env")
}

func TestAskSendsClientEnv(t *testing.T) {
	w := newWarmEnv(t, "t1")
	w.startDaemonWithoutMark(t)
	if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if m := w.marks(); len(m) != 1 || m[0] != "from-client-env" {
		t.Fatalf("marks=%v", m)
	}
}

func TestWarmSendsClientEnv(t *testing.T) {
	w := newWarmEnv(t, "t1")
	w.startDaemonWithoutMark(t)
	if rc := w.run("warm", "--mode", "manual"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	for i := 0; i < 200 && len(w.marks()) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if m := w.marks(); len(m) != 1 || m[0] != "from-client-env" {
		t.Fatalf("marks=%v", m)
	}
}

func TestModelStartingWithDashRejectedClientSide(t *testing.T) {
	for _, cmd := range []string{"ask", "warm"} {
		w := newWarmEnv(t, "t1")
		os.WriteFile(w.cfg, []byte("[backends.claude]\nmodel = \"--dangerously-skip-permissions\"\n"), 0o600)
		args := []string{cmd, "--mode", "manual"}
		if cmd == "ask" {
			args = append(args, "--", "hi")
		}
		if rc := w.run(args...); rc != 2 || !strings.Contains(w.err.String(), "invalid model") {
			t.Fatalf("%s rc=%d err=%q", cmd, rc, w.err.String())
		}
		if _, err := os.Stat(w.sock); err == nil || len(w.spawns()) != 0 {
			t.Fatalf("%s contacted the daemon", cmd)
		}
	}
}

// The zsh plugin pre-warms without CLI_AGENT_LAST_CMD and then asks with it;
// per-terminal variables (TMUX_PANE, ...) also differ between the shell that
// warmed and the one that asks. Neither may replace the warm process.
func TestPrewarmSurvivesLastCmdAndVolatileEnv(t *testing.T) {
	w := newWarmEnv(t, "t1")
	t.Setenv("TMUX_PANE", "%1")
	if rc := w.run("warm", "--mode", "manual"); rc != 0 {
		t.Fatalf("warm rc=%d %s", rc, w.err.String())
	}
	t.Setenv("CLI_AGENT_LAST_CMD", "make")
	t.Setenv("CLI_AGENT_LAST_EXIT", "2")
	t.Setenv("TMUX_PANE", "%7")
	t.Setenv("SHLVL", "3")
	if rc := w.run("ask", "--mode", "manual", "--", "why"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if n := len(w.spawns()); n != 1 {
		t.Fatalf("pre-warmed process was replaced: %d spawns", n)
	}
}

// The last command is already in the prompt; it is not sent as env.
func TestAskDoesNotSendLastCmdEnv(t *testing.T) {
	var reqs []daemon.Request
	var mu sync.Mutex
	a := newAskEnv(t)
	useFakeDaemon(t, a, func(line string, c net.Conn) {
		defer c.Close()
		var r daemon.Request
		_ = json.Unmarshal([]byte(line), &r)
		mu.Lock()
		reqs = append(reqs, r)
		mu.Unlock()
		c.Write([]byte(`{"end":{"ok":false,"reason":"internal"}}` + "\n"))
	})
	t.Setenv("CLI_AGENT_LAST_CMD", "make")
	t.Setenv("CLI_AGENT_LAST_EXIT", "2")
	a.run("ask", "--mode", "manual", "--", "hi")
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, r := range reqs {
		if r.Op != daemon.OpAsk {
			continue
		}
		found = true
		for _, kv := range r.Env {
			if strings.HasPrefix(kv, "CLI_AGENT_LAST_") {
				t.Fatalf("env carries %q", kv)
			}
		}
	}
	if !found {
		t.Fatal("no ask request seen")
	}
}

// fakeAskDaemon serves ask with the given frames (then closes) and counts the
// asks; every other request gets {"end":{"ok":true}}.
func fakeAskDaemon(t *testing.T, a *askEnv, frames ...string) *int {
	t.Helper()
	var mu sync.Mutex
	asks := new(int)
	useFakeDaemon(t, a, func(line string, c net.Conn) {
		defer c.Close()
		if strings.Contains(line, `"op":"ask"`) {
			mu.Lock()
			*asks++
			mu.Unlock()
			for _, f := range frames {
				c.Write([]byte(f + "\n"))
			}
			return
		}
		c.Write([]byte(`{"end":{"ok":true}}` + "\n"))
	})
	return asks
}

// The daemon dies (EOF) after it said the turn was sent: the turn may be
// running, so it is never sent again (not warm, not cold).
func TestAskEOFAfterSentIsACrash(t *testing.T) {
	a := newAskEnv(t)
	asks := fakeAskDaemon(t, a, `{"accepted":true}`, `{"sent":true}`)
	rc := a.run("ask", "--mode", "manual", "--", "hi")
	if rc != 1 || *asks != 1 || len(a.calls(t)) != 0 {
		t.Fatalf("rc=%d asks=%d cold=%d stderr=%q", rc, *asks, len(a.calls(t)), a.err.String())
	}
	if !strings.Contains(a.out.String(), "connection to the warm session lost") || strings.Contains(a.err.String(), "warm session unavailable") {
		t.Fatalf("out=%q err=%q", a.out.String(), a.err.String())
	}
}

func TestAskFailureAfterSentIsACrash(t *testing.T) {
	for _, reason := range []string{"internal", "shutting_down", "spawn failed: x", "bad_request: read: i/o timeout"} {
		a := newAskEnv(t)
		asks := fakeAskDaemon(t, a, `{"accepted":true}`, `{"sent":true}`, `{"end":{"ok":false,"reason":"`+reason+`"}}`)
		rc := a.run("ask", "--mode", "manual", "--", "hi")
		if rc != 1 || *asks != 1 || len(a.calls(t)) != 0 || !strings.Contains(a.out.String(), reason) {
			t.Fatalf("%s: rc=%d asks=%d cold=%d out=%q err=%q", reason, rc, *asks, len(a.calls(t)), a.out.String(), a.err.String())
		}
	}
}

// Accepted but the daemon died before the turn was sent: nothing ran, so
// the cold path may still run it (once).
func TestAskEOFAfterAcceptedBeforeSentFallsBackCold(t *testing.T) {
	a := newAskEnv(t)
	asks := fakeAskDaemon(t, a, `{"accepted":true}`)
	rc := a.run("ask", "--mode", "manual", "--", "hi")
	if rc != 0 || len(a.calls(t)) != 1 || !strings.Contains(a.err.String(), "warm session unavailable") {
		t.Fatalf("rc=%d asks=%d cold=%d err=%q", rc, *asks, len(a.calls(t)), a.err.String())
	}
}

// Ctrl+C while the daemon is silent (before accepted): the user wanted to
// stop, so the turn is not run cold either.
func TestAskCtrlCBeforeAcceptedNeverRunsCold(t *testing.T) {
	acceptTimeout = 300 * time.Millisecond
	t.Cleanup(func() { acceptTimeout = daemon.DefaultAcceptTimeout })
	a := newAskEnv(t)
	useFakeDaemon(t, a, func(line string, c net.Conn) {
		defer c.Close()
		if strings.Contains(line, `"op":"ask"`) {
			a.sigs <- os.Interrupt
			time.Sleep(10 * time.Second)
			return
		}
		c.Write([]byte(`{"end":{"ok":true,"reason":"not_running"}}` + "\n"))
	})
	start := time.Now()
	rc := a.run("ask", "--mode", "manual", "--", "hi")
	if rc != 130 || len(a.calls(t)) != 0 || strings.Contains(a.err.String(), "warm session unavailable") {
		t.Fatalf("rc=%d cold=%d err=%q", rc, len(a.calls(t)), a.err.String())
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

// Ctrl+C before accepted closes the ask connection (the daemon's interrupt
// for a turn it has not reserved yet; an interrupt op would find nothing).
func TestAskCtrlCBeforeAcceptedClosesTheAsk(t *testing.T) {
	a := newAskEnv(t)
	closed := make(chan bool, 1)
	useFakeDaemon(t, a, func(line string, c net.Conn) {
		defer c.Close()
		if strings.Contains(line, `"op":"ask"`) {
			a.sigs <- os.Interrupt
			c.SetReadDeadline(time.Now().Add(2 * time.Second))
			_, err := c.Read(make([]byte, 1))
			closed <- err != nil && !os.IsTimeout(err)
			c.Write([]byte(`{"accepted":true}` + "\n" + `{"sent":true}` + "\n" + `{"event":{"kind":"done"}}` + "\n" + `{"end":{"ok":true}}` + "\n"))
			return
		}
		c.Write([]byte(`{"end":{"ok":true,"reason":"not_running"}}` + "\n"))
	})
	rc := a.run("ask", "--mode", "manual", "--", "hi")
	if !<-closed {
		t.Fatal("the ask connection stayed open after Ctrl+C")
	}
	if rc != 130 || len(a.calls(t)) != 0 {
		t.Fatalf("rc=%d cold=%d err=%q", rc, len(a.calls(t)), a.err.String())
	}
}

// A Ctrl+C that arrived while the daemon was being started (before any ask
// was sent) is honoured: nothing is sent, warm or cold.
func TestAskCtrlCDuringDaemonStartSendsNothing(t *testing.T) {
	a := newAskEnv(t)
	asks := fakeAskDaemon(t, a, `{"accepted":true}`, `{"end":{"ok":false,"reason":"internal"}}`)
	a.sigs <- os.Interrupt // queued before ask looks at it
	rc := a.run("ask", "--mode", "manual", "--", "hi")
	if rc != 130 || *asks != 0 || len(a.calls(t)) != 0 {
		t.Fatalf("rc=%d asks=%d cold=%d err=%q", rc, *asks, len(a.calls(t)), a.err.String())
	}
}

// Ctrl+C after accepted, then the daemon fails before sending the turn:
// the interrupt wins over the cold fallback.
func TestAskCtrlCThenFailureBeforeSentExits130(t *testing.T) {
	a := newAskEnv(t)
	useFakeDaemon(t, a, func(line string, c net.Conn) {
		defer c.Close()
		if strings.Contains(line, `"op":"ask"`) {
			c.Write([]byte(`{"accepted":true}` + "\n"))
			time.Sleep(50 * time.Millisecond)
			a.sigs <- os.Interrupt
			time.Sleep(200 * time.Millisecond)
			c.Write([]byte(`{"end":{"ok":false,"reason":"internal"}}` + "\n"))
			return
		}
		c.Write([]byte(`{"end":{"ok":true}}` + "\n"))
	})
	rc := a.run("ask", "--mode", "manual", "--", "hi")
	if rc != 130 || len(a.calls(t)) != 0 {
		t.Fatalf("rc=%d cold=%d err=%q", rc, len(a.calls(t)), a.err.String())
	}
}

// A wedged daemon does not answer drop either: the cold fallback must not
// wait for it (the drop runs in the background, briefly).
func TestAskNotAcceptedDoesNotWaitForDrop(t *testing.T) {
	acceptTimeout = 100 * time.Millisecond
	t.Cleanup(func() { acceptTimeout = daemon.DefaultAcceptTimeout })
	a := newAskEnv(t)
	useFakeDaemon(t, a, func(line string, c net.Conn) {
		defer c.Close()
		time.Sleep(10 * time.Second) // says nothing, to ask or drop
	})
	start := time.Now()
	if rc := a.run("ask", "--mode", "manual", "--", "hi"); rc != 0 || len(a.calls(t)) != 1 {
		t.Fatalf("rc=%d cold=%d err=%s", rc, len(a.calls(t)), a.err.String())
	}
	if d := time.Since(start); d >= 2*time.Second {
		t.Fatalf("took %v: the cold run waited for drop", d)
	}
}

// spawnPID is the pid of the first backend the daemon spawned (0: none yet).
func (w *warmEnv) spawnPID() int {
	b, _ := os.ReadFile(w.spawnLog)
	l, _, _ := strings.Cut(string(b), "\n")
	var m struct {
		PID int `json:"pid"`
	}
	_ = json.Unmarshal([]byte(l), &m)
	return m.PID
}

// The old daemon stops its backends (a grace period of a few seconds) after closing its
// socket and before releasing its lock: the restart waits for it and the
// ask still runs warm.
func TestAskVersionRestartWaitsForSlowStop(t *testing.T) {
	w := newWarmEnv(t, "t1")
	if err := os.MkdirAll(filepath.Dir(w.sock), 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(w.sock), daemon.LockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	lockFD := int(lock.Fd())
	if err := syscall.Flock(lockFD, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", w.sock)
	if err != nil {
		t.Fatal(err)
	}
	go func() { // an old daemon that is slow to stop
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			if strings.Contains(line, `"op":"stop"`) {
				c.Write([]byte(`{"end":{"ok":true}}` + "\n"))
				c.Close()
				ln.Close()
				time.Sleep(1500 * time.Millisecond)
				_ = syscall.Flock(lockFD, syscall.LOCK_UN)
				return
			}
			c.Write([]byte(`{"end":{"ok":false,"reason":"version"}}` + "\n"))
			c.Close()
		}
	}()
	if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if len(w.spawns()) != 1 || strings.Contains(w.err.String(), "warm session unavailable") {
		t.Fatalf("spawns=%d err=%q", len(w.spawns()), w.err.String())
	}
}

// reset drops the conversation's warm process (it belongs to the old
// conversation), so the next warm starts a fresh one at once.
func TestResetDropsWarmProcess(t *testing.T) {
	w := newWarmEnv(t, "t1")
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if rc := w.run("reset"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	procs, err := daemon.Client{Socket: w.sock}.Status()
	if err != nil || len(procs) != 0 {
		t.Fatalf("procs=%v err=%v", procs, err)
	}
}

// reset never starts a daemon.
func TestResetWithoutDaemonStartsNone(t *testing.T) {
	w := newWarmEnv(t, "t1")
	if rc := w.run("reset"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if _, err := os.Stat(w.sock); err == nil {
		t.Fatal("reset started a daemon")
	}
}

// warm answered busy (a turn runs there under another id) does not leave a
// pending id it just made up: the conversation's next ask would use it.
func TestWarmBusyLeavesNoFreshPendingID(t *testing.T) {
	w := newWarmEnv(t, "slow")
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("FAKE_READY", ready)
	if err := daemon.Ensure(context.Background(), w.sock, func() error { return spawnDaemon(w.env) }); err != nil {
		t.Fatal(err)
	}
	cl := daemon.Client{Socket: w.sock}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		cl.Ask(context.Background(), daemon.Request{V: daemon.Version, Op: daemon.OpAsk, Key: w.key(), Backend: "claude",
			Mode: "manual", SessionID: "22222222-2222-4222-8222-222222222222", Cwd: w.cwd, Prompt: "long", Env: os.Environ()}, daemon.AskHandler{})
	}()
	for i := 0; i < 500; i++ {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	rc := w.run("warm", "--mode", "manual")
	cl.Interrupt(w.key())
	wg.Wait()
	if rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if p, ok := w.pending(); ok {
		t.Fatalf("pending %q left behind", p)
	}
}
