//go:build !windows

package cli

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/daemon"
	"github.com/vitahoang/cli-agent/internal/event"
)

// Upgrading the daemon by draining it in place (spec 2026-12-04 §12.7–9).

// testBinVersion is the version the test binary runs as when it is
// re-executed as the daemon (or as the whole command line): the version of
// the in-process clients ("dev") unless FAKE_BIN_VERSION says otherwise, so
// a test can start an "older build" of the daemon from the same binary.
func testBinVersion() string {
	if v := os.Getenv("FAKE_BIN_VERSION"); v != "" {
		return v
	}
	return "dev"
}

// startDaemonAs starts the test binary as a daemon reporting version v, as
// an older build of cli-agent would be, and waits for it to answer.
func (w *warmEnv) startDaemonAs(t *testing.T, v string) {
	t.Helper()
	spawn := func() error {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		cmd := exec.Command(exe, "daemon", "--serve")
		cmd.Env = append(os.Environ(), "FAKE_BIN_VERSION="+v)
		for _, k := range spawnKeys {
			if val := w.env.Getenv(k); val != "" {
				cmd.Env = append(cmd.Env, k+"="+val)
			}
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
	if err := daemon.Ensure(context.Background(), w.sock, spawn); err != nil {
		t.Fatal(err)
	}
	if b := w.daemonBuild(t); b.Version != v {
		t.Fatalf("daemon build %+v, want version %s", b, v)
	}
}

// daemonBuild is the running daemon's build (zero if none answers).
func (w *warmEnv) daemonBuild(t *testing.T) daemon.Build {
	t.Helper()
	st, err := daemon.Client{Socket: w.sock}.StatusReply()
	if err != nil || st.Build == nil {
		return daemon.Build{}
	}
	return *st.Build
}

type rawTurn struct {
	done chan struct{}
	end  daemon.End
	err  error
	evs  []event.Event
}

// rawAsk runs a turn on conversation key from a raw client, as another
// shell's ask would (that shell holds key's conversation lock; this one
// takes none).
func (w *warmEnv) rawAsk(key, prompt string) *rawTurn {
	r := &rawTurn{done: make(chan struct{})}
	go func() {
		defer close(r.done)
		r.end, r.err = daemon.Client{Socket: w.sock}.Ask(context.Background(), daemon.Request{V: daemon.Version, Op: daemon.OpAsk,
			Key: key, Backend: "claude", Mode: "manual", SessionID: "33333333-3333-4333-8333-333333333333", Cwd: w.home,
			Prompt: prompt, Env: os.Environ()}, daemon.AskHandler{Event: func(e event.Event) { r.evs = append(r.evs, e) }})
	}()
	return r
}

func waitFile(t *testing.T, path string) {
	t.Helper()
	eventuallyT(t, path, func() bool { _, err := os.Stat(path); return err == nil })
}

// A daemon of an older build is drained in place: the turn it is running
// (another shell's) completes there, the new ask waits meanwhile (it is
// never run by the old daemon), and then runs on a new daemon.
func TestAskDrainsOlderDaemonAndRunsOnTheNewOne(t *testing.T) {
	w := newWarmEnv(t, "hold;t1")
	tmp := t.TempDir()
	ready, release := filepath.Join(tmp, "ready"), filepath.Join(tmp, "release")
	t.Setenv("FAKE_READY", ready)
	t.Setenv("FAKE_RELEASE", release)
	w.startDaemonAs(t, "0.9")
	old := w.daemonBuild(t)

	first := w.rawAsk("other-claude", "long")
	waitFile(t, ready)
	b := w.bg("ask", "--mode", "manual", "--", "second")
	eventuallyT(t, "the old daemon to drain", func() bool {
		st, err := daemon.Client{Socket: w.sock}.StatusReply()
		return err == nil && st.Draining
	})
	time.Sleep(200 * time.Millisecond)
	select {
	case rc := <-b.rc:
		t.Fatalf("the ask ended during the drain: rc=%d out=%q err=%q", rc, b.out.String(), b.err.String())
	default:
	}
	if w.stdinHas("second") || len(w.spawns()) != 1 {
		t.Fatalf("the ask reached the old daemon's backend (spawns %d)", len(w.spawns()))
	}

	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first turn", first.done)
	if first.err != nil || !first.end.OK || len(first.evs) == 0 {
		t.Fatalf("first turn: end=%+v err=%v", first.end, first.err)
	}
	if _, ok := first.evs[len(first.evs)-1].(event.Done); !ok {
		t.Fatalf("the first turn did not complete: %v", first.evs)
	}
	rc := b.wait(t, "the new ask")
	if rc != 0 || !strings.Contains(b.out.String(), "Got it: plum.") || strings.Contains(b.err.String(), "unavailable") {
		t.Fatalf("rc=%d out=%q err=%q", rc, b.out.String(), b.err.String())
	}
	now := w.daemonBuild(t)
	if now.PID == 0 || now.PID == old.PID || now.Version != "dev" {
		t.Fatalf("old daemon %+v, now %+v", old, now)
	}
	if len(w.spawns()) != 2 {
		t.Fatalf("spawns %d", len(w.spawns()))
	}
}

func waitFor(t *testing.T, what string, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// The same build is used as it is: no upgrade.
func TestAskSameBuildNoUpgrade(t *testing.T) {
	w := newWarmEnv(t, "t1,t2")
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	pid := w.daemonBuild(t).PID
	if rc := w.run("ask", "--mode", "manual", "--", "two"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if b := w.daemonBuild(t); b.PID != pid || pid == 0 || len(w.spawns()) != 1 {
		t.Fatalf("pid %d -> %+v, spawns %d", pid, b, len(w.spawns()))
	}
}

// warm asks an older daemon to upgrade (and warms nothing in it).
func TestWarmAsksOlderDaemonToUpgrade(t *testing.T) {
	w := newWarmEnv(t, "t1")
	w.startDaemonAs(t, "0.9")
	if rc := w.run("warm", "--mode", "manual"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	eventuallyT(t, "the old daemon to exit", func() bool { return w.daemonBuild(t).Version != "0.9" })
	if len(w.spawns()) != 0 {
		t.Fatalf("spawns %d", len(w.spawns()))
	}
	if _, ok := w.pending(); ok {
		t.Fatal("warm left a pending id it never used")
	}
}

// stubDaemon serves w's socket with reply (called with each request line;
// bare connects send none), records the ops, and stops on "stop".
func (w *warmEnv) stubDaemon(t *testing.T, reply func(op string) string) (ops func() string) {
	t.Helper()
	ln, err := daemon.Listen(w.sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			if line == "" {
				c.Close()
				continue
			}
			var op string
			if _, rest, ok := strings.Cut(line, `"op":"`); ok {
				op, _, _ = strings.Cut(rest, `"`)
			}
			mu.Lock()
			seen = append(seen, op)
			mu.Unlock()
			c.Write([]byte(reply(op)))
			c.Close()
			if op == daemon.OpStop {
				ln.Close()
				return
			}
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(seen, ",")
	}
}

// A daemon that does not know the upgrade op (protocol v2: its version
// error; an early v3 one: bad_request, and no build in status) is sent
// upgrade, then stop, once; the ask then runs on a new daemon.
func TestAskOlderDaemonWithoutUpgradeOpIsStoppedOnce(t *testing.T) {
	for name, reply := range map[string]func(op string) string{
		"v2": func(string) string { return `{"end":{"ok":false,"reason":"version","v":2}}` + "\n" },
		"early v3": func(op string) string {
			switch op {
			case daemon.OpStatus:
				return `{"status":{"processes":[]}}` + "\n" + `{"end":{"ok":true}}` + "\n"
			case daemon.OpStop:
				return `{"end":{"ok":true}}` + "\n"
			}
			return `{"end":{"ok":false,"reason":"bad_request: unknown op \"` + op + `\""}}` + "\n"
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWarmEnv(t, "t1")
			ops := w.stubDaemon(t, reply)
			if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
				t.Fatalf("rc=%d err=%s", rc, w.err.String())
			}
			if got := ops(); got != "status,upgrade,stop" {
				t.Fatalf("ops %q", got)
			}
			if len(w.spawns()) != 1 || !strings.Contains(w.out.String(), "Got it: plum.") || strings.Contains(w.err.String(), "unavailable") {
				t.Fatalf("spawns=%d out=%q err=%q", len(w.spawns()), w.out.String(), w.err.String())
			}
		})
	}
}

// A daemon of a newer protocol is never replaced: the ask runs cold with
// one dim notice.
func TestAskNewerProtocolDaemonRunsColdWithNotice(t *testing.T) {
	w := newWarmEnv(t, "t1")
	t.Setenv("CLI_AGENT_FAKE_WARM", "") // the cold fake
	t.Setenv("CLI_AGENT_FAKE_BACKEND", "1")
	t.Setenv("FAKE_FIXTURES", fixDir+"text.jsonl")
	t.Setenv("FAKE_EXITS", "0")
	ops := w.stubDaemon(t, func(string) string {
		return fmt.Sprintf(`{"end":{"ok":false,"reason":"version","v":%d}}`+"\n", daemon.Version+1)
	})
	if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	got := ops()
	if strings.Contains(got, "upgrade") || strings.Contains(got, "stop") || strings.Contains(got, "ask") {
		t.Fatalf("ops %q", got)
	}
	notice := fmt.Sprintf("(warm session unavailable: the running daemon is newer (protocol v%d))", daemon.Version+1)
	if strings.Count(w.err.String(), "warm session unavailable") != 1 || !strings.Contains(w.err.String(), notice) || w.out.Len() == 0 {
		t.Fatalf("ops=%q out=%q err=%q", got, w.out.String(), w.err.String())
	}
	if len(w.spawns()) != 0 {
		t.Fatalf("spawns %d", len(w.spawns()))
	}
}

// A hung daemon (it takes the connection and never answers) costs the
// status probe's timeout once, then the ask runs cold at once: it is not
// also sent to the daemon to wait for its accept timeout.
func TestAskHungDaemonRunsColdQuickly(t *testing.T) {
	// a long accept timeout: waiting for it too would be unmistakable
	acceptTimeout = 10 * time.Second
	t.Cleanup(func() { acceptTimeout = daemon.DefaultAcceptTimeout })
	a := newAskEnv(t)
	var mu sync.Mutex
	var ops []string
	useFakeDaemon(t, a, func(line string, c net.Conn) {
		defer c.Close()
		if _, rest, ok := strings.Cut(line, `"op":"`); ok {
			op, _, _ := strings.Cut(rest, `"`)
			mu.Lock()
			ops = append(ops, op)
			mu.Unlock()
		}
		time.Sleep(10 * time.Second) // says nothing
	})
	start := time.Now()
	if rc := a.run("ask", "--mode", "manual", "--", "hi"); rc != 0 || len(a.calls(t)) != 1 {
		t.Fatalf("rc=%d cold=%d err=%s", rc, len(a.calls(t)), a.err.String())
	}
	if d := time.Since(start); d > 6*time.Second { // the probe's 2 s plus the cold run
		t.Fatalf("took %v against a hung daemon", d)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, op := range ops {
		if op == daemon.OpAsk {
			t.Fatalf("the ask was sent to the hung daemon too: %v", ops)
		}
	}
	if !strings.Contains(a.err.String(), "did not respond") {
		t.Fatalf("err=%q", a.err.String())
	}
}

// The most common upgrade: the daemon of an older build is idle, holding a
// warm process. The next ask drains it (nothing to finish), and is answered
// warm by a new daemon of this build; the old daemon and its process are
// gone.
func TestAskReplacesIdleOlderDaemon(t *testing.T) {
	w := newWarmEnv(t, "t1")
	w.startDaemonAs(t, "0.9")
	old := w.daemonBuild(t)
	end, err := daemon.Client{Socket: w.sock}.Warm(context.Background(), daemon.Request{Key: w.key(), Backend: "claude",
		Mode: "manual", SessionID: "44444444-4444-4444-8444-444444444444", Cwd: w.home, Env: os.Environ(), Settings: w.settings()})
	if err != nil || !end.OK {
		t.Fatalf("warm %+v %v", end, err)
	}
	eventuallyT(t, "the old warm process", func() bool { return len(w.spawns()) == 1 })
	if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if !strings.Contains(w.out.String(), "Got it: plum.") || strings.Contains(w.err.String(), "unavailable") {
		t.Fatalf("out=%q err=%q", w.out.String(), w.err.String())
	}
	now := w.daemonBuild(t)
	if now.PID == old.PID || now.Version != "dev" || len(w.spawns()) != 2 {
		t.Fatalf("old %+v now %+v spawns %d", old, now, len(w.spawns()))
	}
	// the old daemon exits right after releasing its lock (and is reaped by
	// startDaemonAs); its process ended before that
	if syscall.Kill(w.spawnPID(), 0) == nil {
		t.Fatalf("the old warm process %d still runs", w.spawnPID())
	}
	eventuallyT(t, "the old daemon to exit", func() bool { return syscall.Kill(old.PID, 0) != nil })
}
