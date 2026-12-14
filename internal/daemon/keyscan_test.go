//go:build !windows

package daemon

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestKeyScannerKickPassesKeysAndNeverOverlaps(t *testing.T) {
	got := make(chan string, 4)
	release := make(chan struct{})
	ks := &keyScanner{refresh: func(shell, keys string) {
		got <- shell + "|" + keys
		<-release
	}}
	env := []string{"A=1", "CLI_AGENT_KEYS=toggle=^@ mode=^[[Z", "CLI_AGENT_SHELL=bash", "B=2"}
	ks.kick(env)
	if k := <-got; k != "bash|toggle=^@ mode=^[[Z" {
		t.Fatalf("shell and keys %q", k)
	}
	ks.kick(env) // one is still running: no second scan
	select {
	case k := <-got:
		t.Fatalf("overlapping scan started with %q", k)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	eventually(t, "scan to finish", func() bool { return !ks.running.Load() })
	ks.kick([]string{"X=1"}) // the shell did not export keys: defaults (empty string)
	if k := <-got; k != "|" {
		t.Fatalf("shell and keys %q", k)
	}
}

func TestWarmRequestKicksTheScan(t *testing.T) {
	sock := filepath.Join(shortDir(t), "k.sock")
	ln, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan []string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- ServeHooks(ctx, ln, NewManager(Options{}), Hooks{OnWarm: func(env []string) { seen <- env }})
	}()
	defer func() { cancel(); <-done }()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// not a runnable backend: the warm itself is refused, the hook still fires
	if err := WriteRequest(c, Request{V: Version, Op: OpWarm, Key: "k", Backend: "nope", Env: []string{"CLI_AGENT_KEYS=x"}}); err != nil {
		t.Fatal(err)
	}
	select {
	case env := <-seen:
		if len(env) != 1 || env[0] != "CLI_AGENT_KEYS=x" {
			t.Fatalf("env %v", env)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hook not called")
	}
}
