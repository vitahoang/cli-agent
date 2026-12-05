//go:build !windows

package cli

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/session"
)

// seedIndex adds entries (oldest first) to the claude index.
func (s *sessEnv) seedIndex(t *testing.T, es ...session.Entry) {
	t.Helper()
	for _, e := range es {
		if err := s.store().IndexAdd("claude", e); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIndexFirstMessage(t *testing.T) {
	secret := "ghp_" + strings.Repeat("a1B2", 10)
	got := indexFirst("  why does\n\tthis   fail?  token=" + secret + "\x1b[31m ")
	if strings.Contains(got, secret) || !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("secret kept: %q", got)
	}
	if strings.ContainsAny(got, "\n\t\x1b") || strings.Contains(got, "  ") {
		t.Fatalf("not one clean line: %q", got)
	}
	long := indexFirst(strings.Repeat("é", 100))
	if n := len([]rune(long)); n != 60 {
		t.Fatalf("runes=%d %q", n, long)
	}
	if !strings.HasSuffix(long, "…") {
		t.Fatalf("no ellipsis: %q", long)
	}
	if indexFirst(strings.Repeat("x", 60)) != strings.Repeat("x", 60) {
		t.Fatal("exactly 60 runes must stay whole")
	}
}

func TestResumeListsCurrentScopeOnly(t *testing.T) {
	s := newSessEnv(t)
	now := time.Now()
	k := session.MainKey("claude")
	s.seedIndex(t,
		session.Entry{ID: "old", Key: k, Started: now.Add(-2 * 24 * time.Hour), First: "first chat"},
		session.Entry{ID: "foreign", Key: "deadbeef-claude", Started: now.Add(-3 * time.Hour), First: "other folder"},
		session.Entry{ID: "cur", Key: k, Started: now.Add(-5 * time.Minute), First: "second chat"},
	)
	s.store().Put(k, "cur")
	if rc := s.run("resume"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, s.err.String())
	}
	out := s.out.String()
	if strings.Contains(out, "other folder") {
		t.Fatalf("foreign scope listed:\n%s", out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "1  5m  second chat") || !strings.Contains(lines[0], "current") ||
		!strings.HasPrefix(lines[1], "2  2d  first chat") || strings.Contains(lines[1], "current") {
		t.Fatalf("list:\n%s", out)
	}
}

func TestResumeSetsStoredAndClearsPending(t *testing.T) {
	s := newSessEnv(t)
	k := session.MainKey("claude")
	s.seedIndex(t,
		session.Entry{ID: "one", Key: k, Started: time.Now().Add(-time.Hour), First: "hello there"},
		session.Entry{ID: "two", Key: k, Started: time.Now(), First: "newest"},
	)
	s.store().Put(k, "two")
	s.store().Put(k+".pending", "pend")
	if rc := s.run("resume", "2"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, s.err.String())
	}
	if !strings.Contains(s.out.String(), "✦ resumed: hello there") {
		t.Fatalf("out=%q", s.out.String())
	}
	if id, _ := s.stored(k); id != "one" {
		t.Fatalf("stored=%q", id)
	}
	if _, p := s.stored(k); p != "" {
		t.Fatalf("pending=%q", p)
	}
}

func TestResumeErrors(t *testing.T) {
	s := newSessEnv(t)
	if rc := s.run("resume"); rc != 2 || !strings.Contains(s.err.String(), "no conversations") {
		t.Fatalf("empty list rc=%d err=%q", rc, s.err.String())
	}
	if rc := s.run("resume", "1"); rc != 2 || !strings.Contains(s.err.String(), "no conversations") {
		t.Fatalf("empty resume rc=%d err=%q", rc, s.err.String())
	}
	s.seedIndex(t, session.Entry{ID: "a", Key: session.MainKey("claude"), Started: time.Now(), First: "x"})
	for _, n := range []string{"0", "2", "-1", "abc"} {
		if rc := s.run("resume", n); rc != 2 || s.err.Len() == 0 {
			t.Fatalf("resume %s rc=%d err=%q", n, rc, s.err.String())
		}
	}
	if _, ok, _ := s.store().Get(session.MainKey("claude")); ok {
		t.Fatal("stored id set by a failed resume")
	}
}

func TestResumeFolderScope(t *testing.T) {
	s := newSessEnv(t)
	s.folderScope(t)
	folder, _ := session.Folder(s.cwd, s.home)
	k := session.Key(folder, "claude")
	s.seedIndex(t,
		session.Entry{ID: "mine", Key: k, Started: time.Now(), First: "in this folder"},
		session.Entry{ID: "main", Key: session.MainKey("claude"), Started: time.Now(), First: "main one"},
	)
	if rc := s.run("resume", "1"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, s.err.String())
	}
	if id, _ := s.stored(k); id != "mine" {
		t.Fatalf("stored=%q", id)
	}
	if rc := s.run("resume", "2"); rc != 2 {
		t.Fatalf("main entry visible in folder scope, rc=%d", rc)
	}
}

// A turn that reports its session id puts the conversation in the index; a
// later turn of the same conversation changes nothing.
func TestAskRecordsIndexEntry(t *testing.T) {
	w := newWarmEnv(t, "t1,t2")
	secret := "ghp_" + strings.Repeat("a1B2", 10)
	if rc := w.run("ask", "--mode", "manual", "--", "one "+secret); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	es, _ := w.store().IndexList("claude")
	if len(es) != 1 || es[0].ID != fixSID || es[0].Key != w.key() || !strings.HasPrefix(es[0].First, "one ") ||
		strings.Contains(es[0].First, secret) || time.Since(es[0].Started) > time.Minute {
		t.Fatalf("index %+v", es)
	}
	if rc := w.run("ask", "--mode", "manual", "--", "two"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	es2, _ := w.store().IndexList("claude")
	if len(es2) != 1 || es2[0].First != es[0].First {
		t.Fatalf("index changed: %+v", es2)
	}
}

// resume waits for a turn running in another shell (like reset), then
// switches the conversation.
func TestResumeWaitsForRunningWarmTurn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("lock is a stub on windows")
	}
	w := newWarmEnv(t, "hold;t1")
	w.seedIndex(t, session.Entry{ID: "older", Key: w.key(), Started: time.Now().Add(-time.Hour), First: "older chat"})
	waitReady, release := holdTurns(t)
	waits := lockWaits(t)
	a := w.bg("ask", "--mode", "manual", "--", "one")
	waitReady()
	r := w.bg("resume", "2")
	waitSignal(t, "resume to wait for the lock", waits)
	release()
	if rc := a.wait(t, "ask"); rc != 0 {
		t.Fatalf("ask rc=%d err=%q", rc, a.err.String())
	}
	if rc := r.wait(t, "resume"); rc != 0 {
		t.Fatalf("resume rc=%d err=%q", rc, r.err.String())
	}
	if id, _ := w.stored(w.key()); id != "older" {
		t.Fatalf("stored=%q: the finished turn's id came back after the resume", id)
	}
}

func TestResumeBusyTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("lock is a stub on windows")
	}
	old := resetLockTimeout
	resetLockTimeout = 100 * time.Millisecond
	defer func() { resetLockTimeout = old }()
	s := newSessEnv(t)
	k := session.MainKey("claude")
	s.seedIndex(t, session.Entry{ID: "a", Key: k, Started: time.Now(), First: "x"})
	unlock, err := s.store().Lock(context.Background(), k, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if rc := s.run("resume", "1"); rc != 1 || !strings.Contains(s.err.String(), "conversation busy in another shell") {
		t.Fatalf("rc=%d err=%q", rc, s.err.String())
	}
}
