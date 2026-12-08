//go:build linux || darwin || freebsd || netbsd || openbsd

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A shell killed by SIGKILL leaves its turn folder behind (ADR 0006): the
// next turn, and turn-dir, prune the folders of dead shells.

const deadShellKey = "2147483646-pts_9" // no such pid

func staleFolder(t *testing.T, turns string) string {
	t.Helper()
	p := filepath.Join(turns, deadShellKey)
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "out"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAskTurnDirPrunesDeadSiblings(t *testing.T) {
	a := newAskEnv(t)
	turns := filepath.Join(t.TempDir(), "turns")
	stale := staleFolder(t, turns)
	live := filepath.Join(turns, strconv.Itoa(os.Getpid())+"-pts_1")
	if err := os.MkdirAll(live, 0o700); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(turns, "2147483645-pts_2") // dead pid, but the folder being opened
	if rc := a.run(turnArgs(mine, "--", "hi")...); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("the dead shell's folder survived: %v", err)
	}
	for _, p := range []string{live, mine} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s removed: %v", p, err)
		}
	}
}

// Only a folder inside a directory named "turns" is a candidate: --turn-dir
// pointed somewhere else must never delete its neighbours.
func TestAskTurnDirOutsideTurnsPrunesNothing(t *testing.T) {
	a := newAskEnv(t)
	base := t.TempDir()
	neighbour := staleFolder(t, base)
	if rc := a.run(turnArgs(filepath.Join(base, "mine"), "--", "hi")...); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if _, err := os.Stat(neighbour); err != nil {
		t.Errorf("a neighbour outside turns/ was removed: %v", err)
	}
}

func TestTurnDirPrunesDeadSiblings(t *testing.T) {
	rt := shortRuntimeDir(t)
	stale := staleFolder(t, filepath.Join(rt, "cli-agent", "turns"))
	var out, errs bytes.Buffer
	env := Env{Stdout: &out, Stderr: &errs, Getenv: func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return rt
		}
		return ""
	}}
	if rc := NewRoot("v").Run([]string{"turn-dir", "--tab", strconv.Itoa(os.Getpid()) + ":/dev/pts/4"}, env); rc != 0 {
		t.Fatalf("rc = %d, stderr %q", rc, errs.String())
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("the dead shell's folder survived: %v", err)
	}
	if !strings.Contains(out.String(), "turns") {
		t.Errorf("no folder printed: %q", out.String())
	}
}
