//go:build !windows

package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/session"
)

// Main scope (the default): one conversation per backend for every folder,
// run in $HOME; folder scope: the M1 rule. Every prompt starts with the
// shell's location (spec §4.1, §12.1, §12.4).

const homeNote = " Your tools run in $HOME, so use absolute paths."

// gitRepo makes dir a git repo on branch.
func gitRepo(t *testing.T, dir, branch string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/"+branch+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// bgWith is bg with some environment variables overridden.
func (w *warmEnv) bgWith(extra map[string]string, args ...string) *bgRun {
	b := &bgRun{sigs: make(chan os.Signal, 2), rc: make(chan int, 1)}
	env := w.env
	base := env.Getenv
	env.Getenv = func(k string) string {
		if v, ok := extra[k]; ok {
			return v
		}
		return base(k)
	}
	env.Stdout, env.Stderr, env.Signals = &b.out, &b.err, b.sigs
	go func() { b.rc <- NewRoot("dev").Run(args, env) }()
	return b
}

var cold = map[string]string{"CLI_AGENT_NO_DAEMON": "1"}

// Two folders in main scope: one stored id, one warm process (in $HOME),
// and each prompt says where the shell is.
func TestMainScopeOneConversationAcrossFolders(t *testing.T) {
	w := newWarmEnv(t, "t1,t2")
	proj := w.cwd
	other := filepath.Join(w.home, "other")
	gitRepo(t, other, "dev")
	os.MkdirAll(filepath.Join(other, "src"), 0o755)
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	w.cwd = filepath.Join(other, "src")
	if rc := w.run("ask", "--mode", "manual", "--", "two"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	sp := w.spawns()
	if len(sp) != 1 {
		t.Fatalf("spawns=%d, want one process for both folders", len(sp))
	}
	if sp[0].Cwd != w.home {
		t.Fatalf("warm process runs in %q, want $HOME %q", sp[0].Cwd, w.home)
	}
	if id, _, _ := w.store().Get(session.MainKey("claude")); id != fixSID {
		t.Fatalf("main id %q", id)
	}
	for _, f := range []string{proj, other} {
		if _, ok, _ := w.store().Get(session.Key(f, "claude")); ok {
			t.Fatalf("a folder conversation was stored for %s", f)
		}
	}
	for _, want := range []string{
		"Shell location: " + proj + "." + homeNote,
		"Shell location: " + filepath.Join(other, "src") + " (git repo " + other + ", branch dev)." + homeNote,
	} {
		if !w.stdinHas(want) {
			t.Errorf("no %q in the prompts", want)
		}
	}
}

// Folder scope: one process per folder, each in its folder; no $HOME note.
func TestFolderScopeOneConversationPerFolder(t *testing.T) {
	w := newWarmEnv(t, "t1")
	w.folderScope(t)
	proj := w.cwd
	other := filepath.Join(w.home, "other")
	os.MkdirAll(other, 0o755)
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	w.cwd = other
	if rc := w.run("ask", "--mode", "manual", "--", "two"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	sp := w.spawns()
	if len(sp) != 2 || sp[0].Cwd != proj || sp[1].Cwd != other {
		t.Fatalf("spawns %+v", sp)
	}
	for _, f := range []string{proj, other} {
		if id, _, _ := w.store().Get(session.Key(f, "claude")); id != fixSID {
			t.Fatalf("%s: stored %q", f, id)
		}
	}
	if _, ok, _ := w.store().Get(session.MainKey("claude")); ok {
		t.Fatal("main conversation stored in folder scope")
	}
	if !w.stdinHas(`Shell location: `+proj+`.\n`) || w.stdinHas("Your tools run in") {
		t.Fatal("folder-scope location line missing or carrying the $HOME note")
	}
}

// The cold path: main key, run in $HOME, location line first.
func TestColdMainScopeRunsInHomeWithLocation(t *testing.T) {
	a := newAskEnv(t)
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	c := a.calls(t)
	if len(c) != 1 || c[0].Cwd != a.home {
		t.Fatalf("calls %+v, want one in %q", c, a.home)
	}
	if want := "Shell location: " + a.cwd + "." + homeNote + "\n"; !strings.HasPrefix(c[0].Stdin, want) {
		t.Fatalf("stdin %q does not start with %q", c[0].Stdin, want)
	}
	if id, _, _ := a.store().Get(session.MainKey("claude")); id != reportedID {
		t.Fatalf("main id %q", id)
	}
}

func TestColdFolderScopeKeepsFolderKey(t *testing.T) {
	a := newAskEnv(t)
	if err := os.WriteFile(a.cfg, []byte("[session]\nscope = \"folder\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if id, _, _ := a.store().Get(session.Key(a.cwd, "claude")); id != reportedID {
		t.Fatalf("folder id %q", id)
	}
	if c := a.calls(t); !strings.HasPrefix(c[0].Stdin, "Shell location: "+a.cwd+".\n") {
		t.Fatalf("stdin %q", c[0].Stdin)
	}
}

// A backend turn that runs `cli-agent ask` would wait forever on the lock its
// own ask holds: such an ask (and reset) fails at once.
func TestNestedAskFailsFast(t *testing.T) {
	a := newAskEnv(t)
	base := a.env.Getenv
	a.env.Getenv = func(k string) string {
		if k == "CLI_AGENT_IN_TURN" {
			return "1"
		}
		return base(k)
	}
	unlock, err := a.store().Lock(context.Background(), a.key(), 0) // the outer ask
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if rc := a.run("ask", "--", "hi"); rc != 2 || !strings.Contains(a.err.String(), "cli-agent: can't ask from inside a cli-agent turn") {
		t.Fatalf("ask rc=%d err=%q", rc, a.err.String())
	}
	if rc := a.run("reset"); rc != 2 || !strings.Contains(a.err.String(), "inside a cli-agent turn") {
		t.Fatalf("reset rc=%d err=%q", rc, a.err.String())
	}
	if len(a.calls(t)) != 0 {
		t.Fatal("the backend ran")
	}
}

// Every backend process gets CLI_AGENT_IN_TURN=1, warm and cold.
func TestBackendsRunWithInTurnEnv(t *testing.T) {
	a := newAskEnv(t)
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if c := a.calls(t); c[0].InTurn != "1" {
		t.Fatalf("cold: CLI_AGENT_IN_TURN=%q", c[0].InTurn)
	}
	w := newWarmEnv(t, "t1")
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	if sp := w.spawns(); len(sp) != 1 || sp[0].InTurn != "1" {
		t.Fatalf("warm: %+v", sp)
	}
}

// A cold ask waits for a warm turn of the same conversation, then continues
// it: the two never overlap.
func TestColdAskWaitsForWarmTurn(t *testing.T) {
	w := newWarmEnv(t, "hold")
	log := filepath.Join(t.TempDir(), "cold")
	t.Setenv("FAKE_LOG", log)
	t.Setenv("FAKE_FIXTURES", fixDir+"text.jsonl")
	waitReady, release := holdTurns(t)
	waits := lockWaits(t)
	a := w.bg("ask", "--mode", "manual", "--", "one")
	waitReady()
	b := w.bgWith(cold, "ask", "--mode", "manual", "--", "two")
	waitSignal(t, "the cold ask to wait for the lock", waits)
	if _, err := os.Stat(log); err == nil {
		t.Fatal("the cold run started while the warm turn ran")
	}
	release()
	if rc := a.wait(t, "warm ask"); rc != 0 {
		t.Fatalf("warm rc=%d err=%q", rc, a.err.String())
	}
	if rc := b.wait(t, "cold ask"); rc != 0 {
		t.Fatalf("cold rc=%d err=%q", rc, b.err.String())
	}
	if !strings.Contains(b.err.String(), "waiting for the reply in another shell to finish…") {
		t.Fatalf("no waiting line on stderr: %q", b.err.String())
	}
	b2, _ := os.ReadFile(log)
	if !strings.Contains(string(b2), `"--resume","`+fixSID+`"`) {
		t.Fatalf("the cold run did not continue the warm conversation: %s", b2)
	}
}

// A warm ask waits for a cold run of the same conversation, then continues it.
func TestWarmAskWaitsForColdTurn(t *testing.T) {
	w := newWarmEnv(t, "t1")
	log := filepath.Join(t.TempDir(), "cold")
	t.Setenv("FAKE_LOG", log)
	t.Setenv("FAKE_FIXTURES", fixDir+"text.jsonl")
	waitReady, release := holdTurns(t)
	waits := lockWaits(t)
	a := w.bgWith(cold, "ask", "--mode", "manual", "--", "one")
	waitReady()
	b := w.bg("ask", "--mode", "manual", "--", "two")
	waitSignal(t, "the warm ask to wait for the lock", waits)
	if len(w.spawns()) != 0 || w.stdinHas(`"two`) {
		t.Fatal("the warm ask reached claude while the cold run ran")
	}
	release()
	if rc := a.wait(t, "cold ask"); rc != 0 {
		t.Fatalf("cold rc=%d err=%q", rc, a.err.String())
	}
	if rc := b.wait(t, "warm ask"); rc != 0 {
		t.Fatalf("warm rc=%d err=%q", rc, b.err.String())
	}
	sp := w.spawns()
	if len(sp) != 1 || !slices.Contains(sp[0].Argv, reportedID) {
		t.Fatalf("the warm ask did not resume the cold conversation: %+v", sp)
	}
}
