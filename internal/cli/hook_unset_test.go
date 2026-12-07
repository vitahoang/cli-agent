package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/envtab"
)

func hookCommandOut(t *testing.T, out string) string {
	t.Helper()
	var got struct {
		H struct {
			U struct {
				Command string `json:"command"`
			} `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	return got.H.U.Command
}

func withHookEnviron(t *testing.T, env ...string) {
	t.Helper()
	old := hookEnviron
	hookEnviron = func() []string { return env }
	t.Cleanup(func() { hookEnviron = old })
}

// The hook's own environment (what the commands inherit) loses what the
// tab does not have: AWS_PROFILE from the tab that started the process does
// not leak into this tab's commands. The kept names stay.
func TestHookUnsetsWhatTheTabLacks(t *testing.T) {
	dir := hookDir(t) // the tab exports X
	withHookEnviron(t, "X=1", "AWS_PROFILE=prod", "ZZ=1", "HOME=/h", "PATH=/bin", "CLAUDECODE=1", "CLAUDE_EFFORT=high",
		"CLI_AGENT_IN_TURN=1", "PWD=/p", "BAD-NAME=1")
	code, out, errs := hookRun(t, bashIn, "bash-env", envtab.Current(dir))
	if code != 0 || errs != "" {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	want := "command unset -v AWS_PROFILE ZZ 2>/dev/null; " + envtab.Prefix(envtab.Current(dir), nil) + "echo $X"
	if got := hookCommandOut(t, out); got != want {
		t.Fatalf("command %q, want %q", got, want)
	}
	if strings.Contains(out, "prod") {
		t.Fatal("a value reached the output")
	}
}

// An unrecorded tab (the neutral file): everything but the keep-list and
// the baseline goes.
func TestHookNeutralFile(t *testing.T) {
	dir := hookDir(t)
	if err := envtab.ActivateNeutral(dir); err != nil {
		t.Fatal(err)
	}
	withHookEnviron(t, "X=1", "LANG=C", "LC_ALL=C", "HOME=/h", "PATH=/bin", "AWS_PROFILE=prod")
	_, out, _ := hookRun(t, bashIn, "bash-env", envtab.Current(dir))
	want := "command unset -v AWS_PROFILE X 2>/dev/null; " + envtab.Prefix(envtab.Current(dir), nil) + "echo $X"
	if got := hookCommandOut(t, out); got != want {
		t.Fatalf("command %q, want %q", got, want)
	}
}

// A current.sh of an unknown format, or none at all: nothing is unset, and
// a missing file leaves the command alone (as without the hook).
func TestHookUnknownOrMissingUnsetsNothing(t *testing.T) {
	dir := hookDir(t)
	withHookEnviron(t, "AWS_PROFILE=prod")
	if err := os.WriteFile(envtab.Current(dir), []byte("export X='1'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, out, _ := hookRun(t, bashIn, "bash-env", envtab.Current(dir))
	if got, want := hookCommandOut(t, out), envtab.Prefix(envtab.Current(dir), nil)+"echo $X"; got != want {
		t.Fatalf("command %q, want %q", got, want)
	}
	_, out, _ = hookRun(t, bashIn, "bash-env", filepath.Join(dir, "gone.sh"))
	if out != "" {
		t.Fatalf("missing file: %q", out)
	}
}
