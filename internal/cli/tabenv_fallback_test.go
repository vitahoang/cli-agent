//go:build !windows

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/envtab"
)

// tabEnvFixture is an Env whose state folder is a fresh temp folder; tab is
// the CLI_AGENT_TAB it reports.
func tabEnvFixture(t *testing.T, tab string) (Env, string, *bytes.Buffer) {
	t.Helper()
	root := t.TempDir()
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	var errb bytes.Buffer
	env := Env{Stderr: &errb, Getenv: func(k string) string {
		switch k {
		case "XDG_STATE_HOME":
			return state
		case "HOME":
			return root
		case "CLI_AGENT_TAB":
			return tab
		}
		return ""
	}}
	return env, root, &errb
}

// When this tab cannot be recorded the turn must not run with the previous
// tab's current.sh (nor, unsourced, with the process's environment): the
// neutral file takes its place.
func TestActivateFallsBackToNeutral(t *testing.T) {
	tab := fmt.Sprintf("%d:/dev/pts/7", os.Getpid()) // alive: not pruned
	env, _, errb := tabEnvFixture(t, tab)
	dir := envDir(env)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envtab.Current(dir), envtab.Render([]string{"X=other-tab-secret"}), 0o600); err != nil {
		t.Fatal(err)
	}
	// a folder where the tab file goes: the rename fails
	blockTabFile(t, dir, tab)
	activateTabEnv(env)
	b, err := os.ReadFile(envtab.Current(dir))
	if err != nil || !bytes.Equal(b, envtab.Neutral()) {
		t.Fatalf("current.sh = %q, %v; want the neutral file", b, err)
	}
	if !strings.Contains(errb.String(), "not recorded") || strings.Contains(errb.String(), "secret") {
		t.Fatalf("stderr %q", errb.String())
	}
}

// If even the neutral file cannot be written, current.sh is removed (the
// hook then leaves commands alone) rather than left holding another tab.
func TestActivateRemovesCurrentWhenNeutralFails(t *testing.T) {
	tab := fmt.Sprintf("%d:/dev/pts/7", os.Getpid()) // alive: not pruned
	env, _, errb := tabEnvFixture(t, tab)
	dir := envDir(env)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envtab.Current(dir), envtab.Render([]string{"X=1"}), 0o600); err != nil {
		t.Fatal(err)
	}
	blockTabFile(t, dir, tab)
	old := activateNeutral
	activateNeutral = func(string) error { return errors.New("disk full") }
	t.Cleanup(func() { activateNeutral = old })
	activateTabEnv(env)
	if _, err := os.Lstat(envtab.Current(dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("current.sh still there: %v", err)
	}
	if !strings.Contains(errb.String(), "disk full") {
		t.Fatalf("stderr %q", errb.String())
	}
}

// A CLI_AGENT_TAB that is not "<pid>:<plain tty path>" is ignored for the
// parent's id; nothing is written outside the env folder.
func TestHostileTabIDFallsBackToParent(t *testing.T) {
	long := "7:/dev/" + strings.Repeat("a", 300)
	for name, tab := range map[string]string{
		"dotdot":      "../x",
		"traversal":   "1:/dev/../../etc",
		"dot element": "1:/dev/./x",
		"long":        long,
		"nul":         "1:/dev/pts/1\x00../../x",
		"newline":     "1:/dev/pts/1\n",
		"space":       "1:/dev/a b",
		"slash first": "/etc/passwd:1",
	} {
		t.Run(name, func(t *testing.T) {
			env, root, _ := tabEnvFixture(t, tab)
			if got, want := tabID(env), fmt.Sprintf("%d:", os.Getppid()); got != want {
				t.Fatalf("tabID = %q, want %q", got, want)
			}
			activateTabEnv(env)
			dir := envDir(env)
			want, _ := envtab.TabFile(fmt.Sprintf("%d:", os.Getppid()))
			if _, err := os.Stat(filepath.Join(dir, want)); err != nil {
				t.Fatalf("no %s: %v", want, err)
			}
			_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() && filepath.Dir(p) != dir {
					t.Errorf("file outside the env folder: %s", p)
				}
				return nil
			})
		})
	}
	// well-formed ids are kept
	for _, tab := range []string{"123:", "123:/dev/pts/7", "9:/dev/ttys003", "4:/dev/tty-1"} {
		env, _, _ := tabEnvFixture(t, tab)
		if got := tabID(env); got != tab {
			t.Errorf("tabID(%q) = %q", tab, got)
		}
	}
}

// blockTabFile puts a non-empty folder where tab's file would go, so
// writing the tab file fails.
func blockTabFile(t *testing.T, dir, tab string) {
	t.Helper()
	name, _ := envtab.TabFile(tab)
	if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name, "keep"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}
