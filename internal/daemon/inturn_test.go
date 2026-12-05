//go:build !windows

package daemon

import (
	"slices"
	"testing"
)

// A warm backend process runs with CLI_AGENT_IN_TURN=1 (an `ask` from one of
// its tool calls then fails fast instead of waiting for the lock its own
// turn holds), set once even if the client sent another value; the
// fingerprint ignores it, so it never replaces a process.
func TestWarmProcessGetsInTurnEnv(t *testing.T) {
	h := newMem(t, "ok")
	req := h.req("")
	req.Env = []string{"PATH=/bin", "CLI_AGENT_IN_TURN=0"}
	if end := h.m.Warm(req); !end.OK {
		t.Fatalf("%+v", end)
	}
	env := h.b.session(0).req.Env
	if !slices.Contains(env, "CLI_AGENT_IN_TURN=1") || slices.Contains(env, "CLI_AGENT_IN_TURN=0") || !slices.Contains(env, "PATH=/bin") {
		t.Fatalf("env %q", env)
	}
	req.Env = []string{"PATH=/bin"}
	h.m.Warm(req)
	if n := h.b.spawned(); n != 1 {
		t.Fatalf("spawned %d: the variable changed the fingerprint", n)
	}
}
