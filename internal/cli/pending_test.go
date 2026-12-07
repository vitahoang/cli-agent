//go:build !windows

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Real Claude writes <id>.jsonl as soon as it processed a turn, even one
// that ends in an error result, and then refuses that id as a new
// --session-id ("Session ID … is already in use"). So once a turn may have
// been sent under a pending/preset id, ask either promotes the id the stream
// reported (later asks resume it) or forgets the pending id (later asks use
// a fresh one); and an "already in use" with nothing shown rotates the id
// and retries once.

const (
	pendID   = "11111111-1111-4111-8111-111111111111"
	coldSID  = "8cacf842-1565-4067-b0bb-e76415f96dc4" // text.jsonl's init
	inUseErr = "Error: Session ID " + pendID + " is already in use.\n"
)

// coldFixture writes a fixture made of text.jsonl's init line and extra lines.
func coldFixture(t *testing.T, extra ...string) string {
	t.Helper()
	b, err := os.ReadFile(fixDir + "text.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var init string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, `"subtype":"init"`) {
			init = l
		}
	}
	p := filepath.Join(t.TempDir(), "fx.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(append([]string{init}, extra...), "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func (s *sessEnv) stored(key string) (id string, pending string) {
	id, _, _ = s.store().Get(key)
	pending, _, _ = s.store().Get(key + ".pending")
	return
}

func TestColdTerminalPathsSettlePendingID(t *testing.T) {
	errResult := `{"type":"result","subtype":"success","is_error":true,"session_id":"` + coldSID + `","result":"API Error: 500"}`
	notLogged := `{"type":"result","subtype":"success","is_error":true,"session_id":"` + coldSID + `","result":"Not logged in · Please run /login"}`
	for _, tc := range []struct {
		name     string
		fixture  func(t *testing.T) string
		exit     string
		stderr   string
		rc       int
		wantID   string // stored afterwards ("" none)
		wantPend bool   // pending kept
	}{
		{"error result after init", func(t *testing.T) string { return coldFixture(t, errResult) }, "1", "", 1, coldSID, false},
		{"not logged in after init", func(t *testing.T) string { return coldFixture(t, notLogged) }, "1", "", 3, coldSID, false},
		{"crash after init", func(t *testing.T) string { return coldFixture(t) }, "3", "boom", 1, coldSID, false},
		{"crash before init", func(t *testing.T) string { return "-" }, "3", "boom", 1, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newAskEnv(t)
			if err := a.store().Put(a.key()+".pending", pendID); err != nil {
				t.Fatal(err)
			}
			t.Setenv("FAKE_FIXTURES", tc.fixture(t))
			t.Setenv("FAKE_EXITS", tc.exit)
			t.Setenv("FAKE_STDERR", tc.stderr)
			if rc := a.run("ask", "--mode", "manual", "--", "hi"); rc != tc.rc {
				t.Fatalf("rc=%d out=%q err=%q", rc, a.out.String(), a.err.String())
			}
			if c := a.calls(t); len(c) != 1 || argAfter(c[0].Argv, "--session-id") != pendID {
				t.Fatalf("calls %v", c)
			}
			id, pend := a.stored(a.key())
			if id != tc.wantID || (pend != "") != tc.wantPend {
				t.Fatalf("stored=%q pending=%q", id, pend)
			}
		})
	}
}

// Ctrl+C after the backend started but before it reported a session: the
// pending id may already be taken, so it is forgotten.
func TestColdInterruptBeforeInitForgetsPendingID(t *testing.T) {
	a := newAskEnv(t)
	a.store().Put(a.key()+".pending", pendID)
	ready, _ := a.fakeFiles(t)
	t.Setenv("FAKE_FIXTURES", "-")
	t.Setenv("FAKE_SLEEP", "5s")
	a.sendWhenReady(t, ready, os.Interrupt)
	if rc := a.run("ask", "--mode", "manual", "--", "hi"); rc != 130 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if id, pend := a.stored(a.key()); id != "" || pend != "" {
		t.Fatalf("stored=%q pending=%q", id, pend)
	}
}

// The second ask after a failed first one must not reuse the id.
func TestColdFailedFirstTurnThenNextAskWorks(t *testing.T) {
	a := newAskEnv(t)
	a.store().Put(a.key()+".pending", pendID)
	t.Setenv("FAKE_FIXTURES", coldFixture(t, `{"type":"result","subtype":"success","is_error":true,"session_id":"`+coldSID+`","result":"API Error: 500"}`)+","+fixDir+"text.jsonl")
	t.Setenv("FAKE_EXITS", "1,0")
	a.run("ask", "--mode", "manual", "--", "one")
	if rc := a.run("ask", "--mode", "manual", "--", "two"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	c := a.calls(t)
	if len(c) != 2 || argAfter(c[1].Argv, "--resume") != coldSID {
		t.Fatalf("second call %v", c[len(c)-1].Argv)
	}
}

func TestColdAlreadyInUseRotatesOnce(t *testing.T) {
	a := newAskEnv(t)
	a.store().Put(a.key()+".pending", pendID)
	t.Setenv("FAKE_FIXTURES", "-,"+fixDir+"text.jsonl")
	t.Setenv("FAKE_EXITS", "1,0")
	t.Setenv("FAKE_STDERR", inUseErr+",")
	if rc := a.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d out=%q err=%q", rc, a.out.String(), a.err.String())
	}
	c := a.calls(t)
	if len(c) != 2 || argAfter(c[0].Argv, "--session-id") != pendID {
		t.Fatalf("calls %v", c)
	}
	if id := argAfter(c[1].Argv, "--session-id"); id == pendID || !uuidRe.MatchString(id) {
		t.Fatalf("retry used %q", id)
	}
	if strings.Contains(a.out.String(), "already in use") {
		t.Fatalf("in-use error shown: %q", a.out.String())
	}
	if id, pend := a.stored(a.key()); id != coldSID || pend != "" {
		t.Fatalf("stored=%q pending=%q", id, pend)
	}
	// only once
	b := newAskEnv(t)
	t.Setenv("FAKE_FIXTURES", "-")
	t.Setenv("FAKE_EXITS", "1")
	t.Setenv("FAKE_STDERR", inUseErr)
	if rc := b.run("ask", "--mode", "manual", "--", "hi"); rc != 1 || len(b.calls(t)) != 2 || !strings.Contains(b.out.String(), "already in use") {
		t.Fatalf("rc=%d calls=%d out=%q", rc, len(b.calls(t)), b.out.String())
	}
}

// ---- warm path ----

func (w *warmEnv) warmPending(t *testing.T) string {
	t.Helper()
	if rc := w.run("warm", "--mode", "manual"); rc != 0 {
		t.Fatalf("warm rc=%d %s", rc, w.err.String())
	}
	p, ok := w.pending()
	if !ok {
		t.Fatal("no pending id")
	}
	return p
}

func TestWarmErrorResultPromotesPendingID(t *testing.T) {
	w := newWarmEnv(t, "error,t2")
	w.warmPending(t)
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 1 {
		t.Fatalf("rc=%d out=%q err=%q", rc, w.out.String(), w.err.String())
	}
	if id, pend := w.stored(w.key()); id != fixSID || pend != "" {
		t.Fatalf("stored=%q pending=%q", id, pend)
	}
	// the next ask resumes it, on the same warm process
	if rc := w.run("ask", "--mode", "manual", "--", "two"); rc != 0 || len(w.spawns()) != 1 {
		t.Fatalf("rc=%d spawns=%d err=%q", rc, len(w.spawns()), w.err.String())
	}
}

func TestWarmNotLoggedInPromotesPendingID(t *testing.T) {
	w := newWarmEnv(t, "notlogged")
	w.warmPending(t)
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 3 {
		t.Fatalf("rc=%d out=%q err=%q", rc, w.out.String(), w.err.String())
	}
	if id, pend := w.stored(w.key()); id != fixSID || pend != "" {
		t.Fatalf("stored=%q pending=%q", id, pend)
	}
}

func TestWarmCrashAfterInitPromotesPendingID(t *testing.T) {
	w := newWarmEnv(t, "die")
	w.warmPending(t)
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 1 {
		t.Fatalf("rc=%d out=%q err=%q", rc, w.out.String(), w.err.String())
	}
	if id, pend := w.stored(w.key()); id != fixSID || pend != "" {
		t.Fatalf("stored=%q pending=%q", id, pend)
	}
}

func TestWarmAlreadyInUseRotatesOnce(t *testing.T) {
	w := newWarmEnv(t, "inuse;t1")
	w.store().Put(w.key()+".pending", pendID)
	if rc := w.run("ask", "--mode", "manual", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d out=%q err=%q", rc, w.out.String(), w.err.String())
	}
	sp := w.spawns()
	if len(sp) != 2 || argAfter(sp[0].Argv, "--session-id") != pendID {
		t.Fatalf("spawns %v", sp)
	}
	if id := argAfter(sp[1].Argv, "--session-id"); id == pendID || !uuidRe.MatchString(id) {
		t.Fatalf("retry used %q", id)
	}
	if strings.Contains(w.out.String(), "already in use") || strings.Contains(w.err.String(), "warm session unavailable") {
		t.Fatalf("out=%q err=%q", w.out.String(), w.err.String())
	}
	if id, pend := w.stored(w.key()); id != fixSID || pend != "" {
		t.Fatalf("stored=%q pending=%q", id, pend)
	}
	// only once: a second in-use is a crash, not a third attempt or a cold run
	v := newWarmEnv(t, "inuse")
	if rc := v.run("ask", "--mode", "manual", "--", "hi"); rc != 1 || len(v.spawns()) != 2 || !strings.Contains(v.out.String(), "already in use") {
		t.Fatalf("rc=%d spawns=%d out=%q err=%q", rc, len(v.spawns()), v.out.String(), v.err.String())
	}
}

const intSID = "004a3c69-4b04-4b4e-b090-4324f22a5988" // warm_interrupt.jsonl's init

func (w *warmEnv) signalWhenReady(t *testing.T, sigs ...os.Signal) {
	t.Helper()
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
		for _, s := range sigs {
			w.sigs <- s
		}
	}()
}

func TestWarmInterruptedPromotesPendingID(t *testing.T) {
	w := newWarmEnv(t, "slow")
	// before the warm process starts, so it inherits FAKE_READY
	w.signalWhenReady(t, os.Interrupt)
	w.warmPending(t)
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 130 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	if id, pend := w.stored(w.key()); id != intSID || pend != "" {
		t.Fatalf("stored=%q pending=%q", id, pend)
	}
}

// The second Ctrl+C gives up after abandonWait: the reported id is kept.
func TestWarmAbandonedPromotesPendingID(t *testing.T) {
	w := newWarmEnv(t, "ignore")
	// before the warm process starts, so it inherits FAKE_READY
	w.signalWhenReady(t, os.Interrupt, os.Interrupt)
	w.warmPending(t)
	start := time.Now()
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 130 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("took %v", d)
	}
	if id, pend := w.stored(w.key()); id != intSID || pend != "" {
		t.Fatalf("stored=%q pending=%q", id, pend)
	}
}
