package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/envtab"
)

func hookRun(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	env := Env{Stdout: &out, Stderr: &errb, Stdin: strings.NewReader(stdin), Getenv: func(string) string { return "" }}
	code := NewRoot("dev").Run(append([]string{"hook"}, args...), env)
	return code, out.String(), errb.String()
}

func hookDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "env")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envtab.Current(dir), envtab.Render([]string{"X=1"}), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

const bashIn = `{"session_id":"s","hook_event_name":"PreToolUse","tool_name":"Bash",` +
	`"tool_input":{"command":"echo $X","description":"print X","timeout":5000}}`

// A Bash command gets the prefix; the rest of its input is kept as is; no
// permission decision is ever made.
func TestHookBashPrefixesCommand(t *testing.T) {
	withHookEnviron(t)
	dir := hookDir(t)
	code, out, errs := hookRun(t, bashIn, "bash-env", envtab.Current(dir))
	if code != 0 || errs != "" {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	var got struct {
		H map[string]json.RawMessage `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	if strings.Contains(out, "permissionDecision") || strings.Contains(out, `"decision"`) || strings.Contains(out, "continue") {
		t.Fatalf("the hook must not decide anything: %s", out)
	}
	if string(got.H["hookEventName"]) != `"PreToolUse"` || len(got.H) != 2 {
		t.Fatalf("%s", out)
	}
	var in map[string]any
	if err := json.Unmarshal(got.H["updatedInput"], &in); err != nil {
		t.Fatal(err)
	}
	want := envtab.Prefix(envtab.Current(dir), nil) + "echo $X"
	if in["command"] != want || in["description"] != "print X" || in["timeout"] != 5000.0 || len(in) != 3 {
		t.Fatalf("updatedInput %v, want command %q", in, want)
	}
}

// Anything but a well-formed Bash call: no output, exit 0 (the tool runs
// unchanged; a hook never blocks one).
func TestHookLeavesOthersAlone(t *testing.T) {
	dir := hookDir(t)
	cur := envtab.Current(dir)
	cases := map[string]string{
		"other tool":   `{"tool_name":"Read","tool_input":{"file_path":"/etc/hosts"}}`,
		"malformed":    `{"tool_name":"Bash","tool_input":`,
		"empty":        ``,
		"not object":   `[1,2]`,
		"no command":   `{"tool_name":"Bash","tool_input":{"description":"x"}}`,
		"command type": `{"tool_name":"Bash","tool_input":{"command":42}}`,
		"input type":   `{"tool_name":"Bash","tool_input":"echo"}`,
	}
	for name, in := range cases {
		code, out, errs := hookRun(t, in, "bash-env", cur)
		if code != 0 || out != "" || errs != "" {
			t.Errorf("%s: code=%d out=%q err=%q", name, code, out, errs)
		}
	}
	// no current.sh (no ask has run yet): nothing to source
	code, out, _ := hookRun(t, bashIn, "bash-env", filepath.Join(dir, "missing", "current.sh"))
	if code != 0 || out != "" {
		t.Errorf("missing current.sh: code=%d out=%q", code, out)
	}
	// unknown hook, bad args: still harmless
	for _, args := range [][]string{{"other"}, {}, {"bash-env", "relative/current.sh"}, {"bash-env", cur, "extra"}} {
		code, out, _ := hookRun(t, bashIn, args...)
		if code != 0 || out != "" {
			t.Errorf("%v: code=%d out=%q", args, code, out)
		}
	}
}

// Without an argument the env folder comes from the environment.
func TestHookDefaultFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the per-tab env hook is Unix only")
	}
	withHookEnviron(t)
	state := t.TempDir()
	dir := filepath.Join(state, "cli-agent", "env")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(envtab.Current(dir), nil, 0o600)
	var out bytes.Buffer
	env := Env{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(bashIn), Getenv: func(k string) string {
		if k == "XDG_STATE_HOME" {
			return state
		}
		return ""
	}}
	if code := NewRoot("dev").Run([]string{"hook", "bash-env"}, env); code != 0 || !strings.Contains(out.String(), envtab.Prefix(envtab.Current(dir), nil)) {
		t.Fatalf("code=%d out=%q", code, out.String())
	}
}
