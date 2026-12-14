//go:build !windows

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/doctor"
	"github.com/vitahoang/cli-agent/internal/keymap"
)

func doctorEnv(t *testing.T, plugin string) (Env, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	d, err := os.MkdirTemp("", "cad")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	var out, errb bytes.Buffer
	vars := map[string]string{
		"XDG_RUNTIME_DIR":          d,
		"HOME":                     d,
		"CLI_AGENT_CONFIG":         filepath.Join(d, "config.toml"),
		"CLI_AGENT_PLUGIN_VERSION": plugin,
	}
	vars["XDG_STATE_HOME"] = filepath.Join(d, "state")
	// no Ghostty on PATH unless a test provides one: never scan the real one
	noPath := func(string) (string, error) { return "", errors.New("not found") }
	return Env{Stdout: &out, Stderr: &errb, Getenv: func(k string) string { return vars[k] }, LookPath: noPath}, &out, &errb
}

func TestDoctorPassesWithPluginAndNoDaemon(t *testing.T) {
	env, out, errb := doctorEnv(t, "1")
	if code := NewRoot("9.9").Run([]string{"doctor"}, env); code != 0 {
		t.Fatalf("code %d\n%s%s", code, out, errb)
	}
	want := []string{"PASS  binary", "cli-agent 9.9", "PASS  shell plugin", "WARN  daemon", "not running", "PASS  socket", "PASS  key conflicts"}
	if runtime.GOOS != "darwin" { // macOS always has its own shortcuts to check
		want = append(want, "nothing to check")
	}
	for _, w := range want {
		if !strings.Contains(out.String(), w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
}

func TestDoctorWarnsWithoutPlugin(t *testing.T) {
	env, out, _ := doctorEnv(t, "")
	if code := NewRoot("dev").Run([]string{"doctor"}, env); code != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	if !strings.Contains(out.String(), "WARN  shell plugin") {
		t.Fatalf("%s", out)
	}
}

func TestDoctorFailsOnPluginMismatch(t *testing.T) {
	env, out, _ := doctorEnv(t, "99")
	if code := NewRoot("dev").Run([]string{"doctor"}, env); code != 1 {
		t.Fatalf("code %d\n%s", code, out)
	}
	if !strings.Contains(out.String(), "FAIL  shell plugin") {
		t.Fatalf("%s", out)
	}
}

func TestDoctorJSON(t *testing.T) {
	env, out, _ := doctorEnv(t, "1")
	if code := NewRoot("dev").Run([]string{"doctor", "--json"}, env); code != 0 {
		t.Fatalf("code %d", code)
	}
	var got struct {
		OK     bool           `json:"ok"`
		Checks []doctor.Check `json:"checks"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || !got.OK || len(got.Checks) != 7 {
		t.Fatalf("%v %s", err, out)
	}
}

func TestDoctorLongRuntimeDirReportsFallback(t *testing.T) {
	env, out, _ := doctorEnv(t, "1")
	long := "/" + strings.Repeat("a", 120)
	g := env.Getenv
	env.Getenv = func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return long
		}
		return g(k)
	}
	NewRoot("dev").Run([]string{"doctor"}, env)
	if !strings.Contains(out.String(), "fallback /tmp/cli-agent-") {
		t.Fatalf("%s", out)
	}
}

func TestDoctorBadConfigAndUsage(t *testing.T) {
	env, out, _ := doctorEnv(t, "1")
	if err := os.WriteFile(env.Getenv("CLI_AGENT_CONFIG"), []byte("default_backend = ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := NewRoot("dev").Run([]string{"doctor"}, env); code != 1 || !strings.Contains(out.String(), "FAIL  config") {
		t.Fatalf("code %d\n%s", code, out)
	}
	if code := NewRoot("dev").Run([]string{"doctor", "--bogus"}, env); code != 2 {
		t.Fatalf("usage code %d", code)
	}
}

// fakeGhostty is a script that prints a binding on ctrl+space.
func fakeGhostty(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ghostty")
	body := "#!/bin/sh\necho 'keybind = ctrl+space=toggle_quick_terminal'\n"
	if err := os.WriteFile(p, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDoctorReportsKeyConflictsAndCaches(t *testing.T) {
	env, out, _ := doctorEnv(t, "1")
	gh := fakeGhostty(t)
	env.LookPath = func(n string) (string, error) {
		if n == "ghostty" {
			return gh, nil
		}
		return "", errors.New("not found")
	}
	env.Getenv = withVars(env.Getenv, map[string]string{"CLI_AGENT_KEYS": "toggle=^@ mode=^[[Z backend=^[a newline=^[^M"})
	if code := NewRoot("dev").Run([]string{"doctor"}, env); code != 0 {
		t.Fatalf("a conflict is a warning, not a failure: %d\n%s", code, out)
	}
	for _, w := range []string{"WARN  key conflicts", "toggle ctrl+space is taken by Ghostty: toggle_quick_terminal",
		"set CLI_AGENT_KEY_TOGGLE (etc.) to another key, or unbind it in Ghostty/macOS"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
	cache := filepath.Join(env.Getenv("XDG_STATE_HOME"), "cli-agent", "keymap.json")
	st, err := os.Stat(cache)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("cache: %v %v", st, err)
	}
	// a second run reads the fresh cache: Ghostty is not asked again
	if err := os.Remove(gh); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	NewRoot("dev").Run([]string{"doctor"}, env)
	if !strings.Contains(out.String(), "toggle ctrl+space is taken by Ghostty") {
		t.Errorf("cache not used:\n%s", out)
	}
}

// Doctor scans for the shell it runs in, with that shell's key notation and
// its own cache, and a key it cannot read is a note, not a failure.
func TestDoctorKeysPerShellAndSkippedNote(t *testing.T) {
	env, out, _ := doctorEnv(t, "1")
	gh := fakeGhostty(t)
	env.LookPath = func(n string) (string, error) {
		if n == "ghostty" {
			return gh, nil
		}
		return "", errors.New("not found")
	}
	env.Getenv = withVars(env.Getenv, map[string]string{
		"SHELL":          "/bin/bash",
		"CLI_AGENT_KEYS": `toggle=\C-@ mode=\e[1;5C`,
	})
	if code := NewRoot("dev").Run([]string{"doctor"}, env); code != 0 {
		t.Fatalf("a skipped key is a note, not a failure: %d\n%s", code, out)
	}
	for _, w := range []string{"toggle ctrl+space is taken by Ghostty", "skipped a key it cannot read: mode:"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
	state := filepath.Join(env.Getenv("XDG_STATE_HOME"), "cli-agent")
	if _, err := os.Stat(filepath.Join(state, "keymap-bash.json")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(state, "keymap.json")); err == nil {
		t.Error("bash scan wrote zsh's cache")
	}
}

func withVars(get func(string) string, extra map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := extra[k]; ok {
			return v
		}
		return get(k)
	}
}

// The plugin's exports are only trusted when they come from doctor's own
// parent shell; the pid is read from the real process, so the test uses it.
func TestDoctorPluginInheritedFromAnotherShell(t *testing.T) {
	env, out, _ := doctorEnv(t, "1")
	base := env.Getenv
	pid := "1" // never doctor's parent in a test run
	env.Getenv = func(k string) string {
		switch k {
		case "CLI_AGENT_SHELL":
			return "zsh"
		case "CLI_AGENT_SHELL_PID":
			return pid
		case "SHELL":
			return "/bin/bash"
		}
		return base(k)
	}
	if code := NewRoot("dev").Run([]string{"doctor"}, env); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if s := out.String(); !strings.Contains(s, "inherited from another shell") || !strings.Contains(s, "cli-agent.plugin.bash") {
		t.Fatalf("%s", s)
	}
	out.Reset()
	pid = strconv.Itoa(os.Getppid())
	NewRoot("dev").Run([]string{"doctor"}, env)
	if s := out.String(); !strings.Contains(s, "PASS  shell plugin") {
		t.Fatalf("%s", s)
	}
}

// Keys inherited from another shell are written in that shell's notation, so
// they are ignored: doctor reads the resolved shell's defaults instead.
func TestDoctorInheritedKeysUseResolvedShellDefaults(t *testing.T) {
	env, out, _ := doctorEnv(t, "1")
	gh := fakeGhostty(t)
	env.LookPath = func(n string) (string, error) {
		if n == "ghostty" {
			return gh, nil
		}
		return "", errors.New("not found")
	}
	base := env.Getenv
	env.Getenv = func(k string) string {
		switch k {
		case "CLI_AGENT_SHELL":
			return "zsh"
		case "CLI_AGENT_SHELL_PID":
			return "1" // never doctor's parent in a test run
		case "SHELL":
			return "/bin/bash"
		case "CLI_AGENT_KEYS":
			return "toggle=^@ mode=^[[Z backend=^[a newline=^[^M" // zsh notation
		}
		return base(k)
	}
	if code := NewRoot("dev").Run([]string{"doctor"}, env); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	s := out.String()
	if strings.Contains(s, "skipped a key it cannot read") {
		t.Errorf("inherited zsh keys were parsed as bash:\n%s", s)
	}
	// the bash default toggle is ctrl+space, so the Ghostty conflict shows
	if !strings.Contains(s, "toggle ctrl+space is taken by Ghostty") {
		t.Errorf("bash defaults not used:\n%s", s)
	}
	cache := filepath.Join(env.Getenv("XDG_STATE_HOME"), "cli-agent", "keymap-bash.json")
	b, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	var r keymap.Result
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	if r.Keys != keymap.DefaultKeysFor("bash") {
		t.Errorf("cache keys = %q, want the bash defaults", r.Keys)
	}
}
