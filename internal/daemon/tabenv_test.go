//go:build !windows

package daemon

import (
	"context"
	"strings"
	"testing"
)

const testSettings = "/state/cli-agent/env/claude-settings.json"

// Main session (a request with the hook's settings file): an environment
// change does not replace the warm process. One process serves every tab;
// its commands take the tab's environment from the hook instead.
func TestMainScopeEnvChangeKeepsProcess(t *testing.T) {
	h := newMem(t, "ok")
	r := h.req("one")
	r.Settings = testSettings
	r.Env = []string{"PATH=/bin", "X=one"}
	if res := h.ask(context.Background(), r); !res.end.OK {
		t.Fatalf("%+v", res.end)
	}
	if got := h.b.session(0).req.Settings; got != testSettings {
		t.Fatalf("settings not passed to the backend: %q", got)
	}
	r.Prompt, r.Env = "two", []string{"PATH=/usr/bin", "X=two", "SECRET=s"}
	if res := h.ask(context.Background(), r); !res.end.OK {
		t.Fatalf("%+v", res.end)
	}
	if w := h.m.Warm(r); !w.OK {
		t.Fatalf("%+v", w)
	}
	if n := h.b.spawned(); n != 1 {
		t.Fatalf("spawned %d: an env change replaced the main process", n)
	}
	if got := h.b.session(0).entries(); got != "turn:one turn:two" {
		t.Fatalf("log %q", got)
	}
	// the settings file is part of the fingerprint: without it (folder
	// scope) the process is another one
	r.Settings, r.Prompt = "", "three"
	if res := h.ask(context.Background(), r); !res.end.OK || h.b.spawned() != 2 {
		t.Fatalf("%+v spawned %d", res.end, h.b.spawned())
	}
}

// Folder scope (no settings): today's behaviour, an env change replaces the
// idle process.
func TestFolderScopeEnvChangeReplacesProcess(t *testing.T) {
	h := newMem(t, "ok")
	r := h.req("one")
	r.Env = []string{"PATH=/bin", "X=one"}
	h.ask(context.Background(), r)
	r.Env = []string{"PATH=/bin", "X=two"}
	if res := h.ask(context.Background(), r); !res.end.OK {
		t.Fatalf("%+v", res.end)
	}
	if n := h.b.spawned(); n != 2 {
		t.Fatalf("spawned %d, want 2", n)
	}
	if s := h.b.session(1).req.Settings; s != "" {
		t.Fatalf("settings %q", s)
	}
}

func TestSettingsMustBeAbsolute(t *testing.T) {
	h := newMem(t, "ok")
	for _, s := range []string{"rel.json", "-x"} {
		r := h.req("x")
		r.Settings = s
		if end := h.m.Warm(r); end.OK || !strings.HasPrefix(end.Reason, ReasonBadRequest) {
			t.Errorf("%q: %+v", s, end)
		}
	}
}
