//go:build !windows

package cli

import (
	"os"
	"strings"
	"testing"
)

const coldCacheNote = "(cold cache: this reply built the prompt cache, so it was slower)"

// text.jsonl: 17335 cache-write vs 11837 cache-read tokens.
func TestAskColdCacheNoteColdPathTTY(t *testing.T) {
	a := newAskEnv(t)
	a.env.ForceTTY = true
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if got := a.out.String(); !strings.HasSuffix(got, "hello from claude\n\x1b[2m"+coldCacheNote+"\x1b[0m\n") {
		t.Fatalf("got %q", got)
	}
}

func TestAskColdCacheNoteNeverWithoutTTY(t *testing.T) {
	a := newAskEnv(t)
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if got := a.out.String(); got != "hello from claude\n" {
		t.Fatalf("got %q", got)
	}
}

func TestAskColdCacheNoteConfigOffAndThreshold(t *testing.T) {
	for cfg, want := range map[string]bool{
		"[render]\ncold_cache_note = 0\n":     false,
		"[render]\ncold_cache_note = 17335\n": false, // writes must exceed it
		"[render]\ncold_cache_note = 17334\n": true,
	} {
		a := newAskEnv(t)
		a.env.ForceTTY = true
		if err := os.WriteFile(a.cfg, []byte(cfg), 0o644); err != nil {
			t.Fatal(err)
		}
		if rc := a.run("ask", "--", "hi"); rc != 0 {
			t.Fatalf("rc=%d err=%q", rc, a.err.String())
		}
		if has := strings.Contains(a.out.String(), coldCacheNote); has != want {
			t.Errorf("%q: note=%v want %v: %q", cfg, has, want, a.out.String())
		}
	}
}

// Warm path: turn 1 wrote 13956 and read 11839 (note); turn 2 wrote 3822 and
// read 25795 (no note).
func TestAskColdCacheNoteViaDaemon(t *testing.T) {
	w := newWarmEnv(t, "t1,t2")
	w.env.ForceTTY = true
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if !strings.Contains(w.out.String(), coldCacheNote) {
		t.Fatalf("turn 1 should show the note: %q", w.out.String())
	}
	w.out.Reset()
	if rc := w.run("ask", "--mode", "manual", "--", "two"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, w.err.String())
	}
	if strings.Contains(w.out.String(), coldCacheNote) {
		t.Fatalf("turn 2 should not show the note: %q", w.out.String())
	}
}
