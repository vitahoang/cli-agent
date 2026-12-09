package daemon

import (
	"context"
	"os"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/vitahoang/cli-agent/internal/keymap"
)

// Hooks are optional callbacks the server makes; Serve uses none.
type Hooks struct {
	// OnWarm runs (without blocking the request) when a warm request
	// arrives, with the client's environment.
	OnWarm func(env []string)
}

// keyScanner runs the key-conflict scan in the background: never two at once,
// and keymap.Refresh itself skips it while the cache is under a day old.
type keyScanner struct {
	running atomic.Bool
	refresh func(shell, keys string)
}

// newKeyScanner scans for real and writes the per-shell keymap.json to the state dir.
func newKeyScanner(ctx context.Context) *keyScanner {
	home, _ := os.UserHomeDir()
	dir := keymap.StateDir(os.Getenv, runtime.GOOS, home)
	return &keyScanner{refresh: func(shell, keys string) {
		_, _ = keymap.Refresh(ctx, dir, shell, keys, keymap.RealEnv())
	}}
}

// kick starts a refresh for the shell and keys the client's environment
// carries (CLI_AGENT_SHELL and CLI_AGENT_KEYS, empty when unset), unless one is
// already running.
func (k *keyScanner) kick(env []string) {
	if !k.running.CompareAndSwap(false, true) {
		return
	}
	var shell, keys string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CLI_AGENT_KEYS="); ok {
			keys = v
		}
		if v, ok := strings.CutPrefix(kv, "CLI_AGENT_SHELL="); ok {
			shell = v
		}
	}
	go func() {
		defer k.running.Store(false)
		k.refresh(shell, keys)
	}()
}
