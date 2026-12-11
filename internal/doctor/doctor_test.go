package doctor

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/keymap"
)

func base() Inputs {
	return Inputs{
		Version:       "1.2.3",
		Exe:           "/usr/bin/cli-agent",
		PluginVersion: "1",
		DaemonVersion: 2,
		Probe:         func() (Daemon, error) { return Daemon{Version: 2, Processes: 1}, nil },
		Socket:        Socket{Path: "/run/u/cli-agent/daemon.sock", Preferred: "/run/u/cli-agent/daemon.sock"},
	}
}

func byName(r Report, name string) Check {
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	return Check{}
}

func TestAllPass(t *testing.T) {
	r := Run(base())
	if r.Failed() {
		t.Fatalf("%+v", r)
	}
	names := []string{}
	for _, c := range r.Checks {
		names = append(names, c.Name)
	}
	want := "binary,config,shell plugin,daemon,socket,key conflicts,tab environment"
	if strings.Join(names, ",") != want {
		t.Fatalf("order %v", names)
	}
	if c := byName(r, "key conflicts"); c.Status != Skip || !strings.Contains(c.Detail, "not checked") {
		t.Fatalf("%+v", c)
	}
	if c := byName(r, "binary"); c.Status != Pass || !strings.Contains(c.Detail, "1.2.3") {
		t.Fatalf("%+v", c)
	}
}

func TestConfigFailure(t *testing.T) {
	in := base()
	in.ConfigPath, in.ConfigErr = "/c/config.toml", errors.New("line 3: bad value")
	c := byName(Run(in), "config")
	if c.Status != Fail || !strings.Contains(c.Detail, "bad value") || c.Hint == "" {
		t.Fatalf("%+v", c)
	}
}

func TestPluginChecks(t *testing.T) {
	cases := []struct {
		val  string
		want Status
	}{{"1", Pass}, {"", Warn}, {"0", Fail}, {"x", Fail}, {"99", Fail}}
	for _, k := range cases {
		in := base()
		in.PluginVersion = k.val
		c := byName(Run(in), "shell plugin")
		if c.Status != k.want {
			t.Errorf("%q: %+v", k.val, c)
		}
		if k.want != Pass && c.Hint == "" {
			t.Errorf("%q: no hint", k.val)
		}
	}
}

func TestDaemonChecks(t *testing.T) {
	in := base()
	in.Probe = func() (Daemon, error) { return Daemon{}, ErrNotRunning }
	if c := byName(Run(in), "daemon"); c.Status != Warn || c.Hint == "" {
		t.Fatalf("not running must WARN with a hint: %+v", c)
	}
	in.Probe = func() (Daemon, error) { return Daemon{Version: 2, Build: "1.2.3", Processes: 1}, nil }
	if c := byName(Run(in), "daemon"); c.Status != Pass || !strings.Contains(c.Detail, "1.2.3") {
		t.Fatalf("same build must PASS: %+v", c)
	}
	in.Probe = func() (Daemon, error) { return Daemon{Version: 2, Build: "1.2.2", Stale: true}, nil }
	if c := byName(Run(in), "daemon"); c.Status != Warn || !strings.Contains(c.Detail, "older build") ||
		!strings.Contains(c.Detail, "it will be replaced on the next question") || !strings.Contains(c.Detail, "1.2.2") {
		t.Fatalf("older build must WARN: %+v", c)
	}
	in.Probe = func() (Daemon, error) { return Daemon{Version: 1}, nil }
	if c := byName(Run(in), "daemon"); c.Status != Warn || !strings.Contains(c.Detail, "older build") ||
		!strings.Contains(c.Detail, "protocol 1") || !strings.Contains(c.Detail, "it will be replaced on the next question") {
		t.Fatalf("older protocol must WARN: %+v", c)
	}
	in.Probe = func() (Daemon, error) { return Daemon{Version: 3}, nil }
	if c := byName(Run(in), "daemon"); c.Status != Fail || !strings.Contains(c.Detail, "3") || c.Hint == "" {
		t.Fatalf("newer protocol must FAIL: %+v", c)
	}
	in.Probe = func() (Daemon, error) { return Daemon{Version: 2, Draining: true}, nil }
	if c := byName(Run(in), "daemon"); c.Status != Warn || !strings.Contains(c.Detail, "upgrading") {
		t.Fatalf("draining must WARN: %+v", c)
	}
	in.Probe = func() (Daemon, error) { return Daemon{}, errors.New("boom") }
	if c := byName(Run(in), "daemon"); c.Status != Fail {
		t.Fatalf("other error: %+v", c)
	}
}

func TestSocketCheck(t *testing.T) {
	in := base()
	c := byName(Run(in), "socket")
	if c.Status != Pass || !strings.Contains(c.Detail, "preferred") {
		t.Fatalf("%+v", c)
	}
	in.Socket = Socket{Path: "/tmp/cli-agent-1/daemon.sock", Preferred: "/very/long/daemon.sock", FellBack: true}
	c = byName(Run(in), "socket")
	if c.Status != Pass || !strings.Contains(c.Detail, "fallback") || !strings.Contains(c.Detail, "/very/long/daemon.sock") {
		t.Fatalf("%+v", c)
	}
}

func TestVerdictNamesFirstFailureAndExit(t *testing.T) {
	in := base()
	in.PluginVersion = "99"
	in.ConfigErr = errors.New("bad")
	r := Run(in)
	if !r.Failed() {
		t.Fatal("must fail")
	}
	if !strings.Contains(r.Verdict, "config") || strings.Contains(r.Verdict, "shell plugin") {
		t.Fatalf("verdict %q", r.Verdict)
	}
	if !strings.Contains(r.Verdict, byName(r, "config").Hint) {
		t.Fatalf("verdict lacks the hint: %q", r.Verdict)
	}
}

func TestWarnDoesNotFail(t *testing.T) {
	in := base()
	in.Probe = func() (Daemon, error) { return Daemon{}, ErrNotRunning }
	r := Run(in)
	if r.Failed() {
		t.Fatal("WARN must not fail")
	}
	if !strings.Contains(r.Verdict, "warning") {
		t.Fatalf("verdict %q", r.Verdict)
	}
}

func TestTextOutput(t *testing.T) {
	in := base()
	in.PluginVersion = "99"
	var b strings.Builder
	Run(in).WriteText(&b)
	out := b.String()
	for _, w := range []string{"PASS  binary", "FAIL  shell plugin", "skip  key conflicts", "  -> "} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
}

func TestJSONOutput(t *testing.T) {
	in := base()
	in.PluginVersion = "99"
	var b strings.Builder
	if err := Run(in).WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var got struct {
		OK      bool   `json:"ok"`
		Verdict string `json:"verdict"`
		Checks  []struct {
			Name, Status, Detail, Hint string
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(b.String()), &got); err != nil {
		t.Fatal(err, b.String())
	}
	if got.OK || len(got.Checks) != 7 || got.Checks[2].Status != "FAIL" || got.Checks[5].Status != "skip" {
		t.Fatalf("%+v", got)
	}
}

func keysResult(cs ...keymap.Conflict) func() (keymap.Result, error) {
	return func() (keymap.Result, error) {
		return keymap.Result{Sources: []string{"Ghostty", "macOS"}, Conflicts: cs}, nil
	}
}

func TestKeyConflictsPass(t *testing.T) {
	in := base()
	in.Keys = keysResult()
	c := byName(Run(in), "key conflicts")
	if c.Status != Pass || !strings.Contains(c.Detail, "Ghostty, macOS") {
		t.Fatalf("%+v", c)
	}
	in.Keys = func() (keymap.Result, error) { return keymap.Result{}, nil }
	if c := byName(Run(in), "key conflicts"); c.Status != Pass || !strings.Contains(c.Detail, "nothing to check") {
		t.Fatalf("%+v", c)
	}
}

func TestKeyConflictsWarnOneLineEach(t *testing.T) {
	in := base()
	in.Keys = keysResult(
		keymap.Conflict{Action: "toggle", Chord: "ctrl+space", Source: "macOS", Owner: "select previous input source"},
		keymap.Conflict{Action: "backend", Chord: "alt+a", Source: "Ghostty", Owner: "copy_to_clipboard"})
	r := Run(in)
	c := byName(r, "key conflicts")
	if c.Status != Warn || r.Failed() {
		t.Fatalf("%+v", c)
	}
	if lines := strings.Split(c.Detail, "\n"); len(lines) != 2 ||
		!strings.Contains(lines[0], "toggle ctrl+space") || !strings.Contains(lines[1], "backend alt+a") {
		t.Errorf("detail %q", c.Detail)
	}
	if c.Hint != "set CLI_AGENT_KEY_TOGGLE (etc.) to another key, or unbind it in Ghostty/macOS" {
		t.Errorf("hint %q", c.Hint)
	}
	if strings.Contains(r.Verdict, "\n") || !strings.Contains(r.Verdict, "key conflicts") {
		t.Errorf("verdict %q", r.Verdict)
	}
	var b strings.Builder
	r.WriteText(&b)
	if !strings.Contains(b.String(), "WARN  key conflicts  toggle ctrl+space") || !strings.Contains(b.String(), "\n"+strings.Repeat(" ", 21)+"backend alt+a") {
		t.Errorf("text:\n%s", b.String())
	}
}

// A key the scan could not read is a note on the check, never a failure, and
// it shows with or without conflicts.
func TestKeyConflictsSkippedKeysAreANote(t *testing.T) {
	in := base()
	in.Keys = func() (keymap.Result, error) {
		return keymap.Result{Sources: []string{"Ghostty"}, Skipped: []string{`mode: unsupported key "^[[1;5C"`}}, nil
	}
	r := Run(in)
	c := byName(r, "key conflicts")
	if c.Status != Pass || r.Failed() || !strings.Contains(c.Detail, `skipped a key it cannot read: mode: unsupported key "^[[1;5C"`) {
		t.Fatalf("%+v", c)
	}
	in.Keys = func() (keymap.Result, error) {
		return keymap.Result{Skipped: []string{"mode: x"}, Conflicts: []keymap.Conflict{
			{Action: "toggle", Chord: "ctrl+space", Source: "macOS", Owner: "o"}}}, nil
	}
	c = byName(Run(in), "key conflicts")
	if c.Status != Warn || !strings.Contains(c.Detail, "toggle ctrl+space") || !strings.Contains(c.Detail, "skipped a key it cannot read: mode: x") {
		t.Fatalf("%+v", c)
	}
}

func TestKeyConflictsScanError(t *testing.T) {
	in := base()
	in.Keys = func() (keymap.Result, error) { return keymap.Result{}, errors.New("disk full") }
	if c := byName(Run(in), "key conflicts"); c.Status != Warn || !strings.Contains(c.Detail, "disk full") {
		t.Fatalf("%+v", c)
	}
}

func TestResolveShell(t *testing.T) {
	cases := []struct {
		name              string
		shell, pid, login string
		ppid              int
		want              string
		inherited         bool
	}{
		{"set, pid matches", "bash", "42", "/bin/zsh", 42, "bash", false},
		{"set, other pid falls back", "bash", "41", "/bin/zsh", 42, "zsh", true},
		{"set, pid unset falls back", "bash", "", "/bin/fish", 42, "fish", false},
		{"pid not a number falls back", "bash", "x", "/bin/zsh", 42, "zsh", true},
		{"unset", "", "", "/bin/zsh", 42, "zsh", false},
		{"login shell -bash", "", "", "-bash", 42, "bash", false},
		{"pwsh-preview", "", "", "/opt/microsoft/powershell/7-preview/pwsh-preview", 42, "pwsh", false},
		{"full path fish", "", "", "/usr/bin/fish", 42, "fish", false},
		{"unknown", "", "", "/bin/tcsh", 42, "unknown", false},
		{"empty", "", "", "", 42, "unknown", false},
		{"set but unknown name", "nu", "42", "/bin/zsh", 42, "unknown", false},
	}
	for _, c := range cases {
		in := base()
		in.PluginShell, in.PluginShellPID, in.LoginShell, in.ParentPID = c.shell, c.pid, c.login, c.ppid
		if got, inherited := ResolveShell(in); got != c.want || inherited != c.inherited {
			t.Errorf("%s: got %q, inherited %v; want %q, %v", c.name, got, inherited, c.want, c.inherited)
		}
	}
}

func TestPluginHintPerShell(t *testing.T) {
	cases := []struct {
		shell    string
		contains []string
	}{
		{"zsh", []string{"cli-agent.plugin.zsh", "~/.zshrc", "exec zsh"}},
		{"bash", []string{"cli-agent.plugin.bash", "~/.bashrc", "exec bash"}},
		{"fish", []string{"fisher install", "conf.d/", "functions/", "~/.config/fish", "exec fish"}},
		{"pwsh", []string{"Import-Module", "CliAgent.psd1", "$PROFILE", "restart pwsh"}},
		{"unknown", []string{"cli-agent.plugin.zsh", "cli-agent.plugin.bash", "fisher", "CliAgent.psd1"}},
	}
	for _, c := range cases {
		in := base()
		in.PluginVersion = ""
		in.LoginShell = "/bin/" + c.shell
		if c.shell == "unknown" {
			in.LoginShell = "/bin/tcsh"
		}
		got := byName(Run(in), "shell plugin")
		if got.Status != Warn {
			t.Errorf("%s: %+v", c.shell, got)
		}
		for _, w := range c.contains {
			if !strings.Contains(got.Hint, w) {
				t.Errorf("%s: hint %q lacks %q", c.shell, got.Hint, w)
			}
		}
	}
}

func TestProtocolMismatchNamesRestart(t *testing.T) {
	in := base()
	in.PluginVersion = "99"
	in.LoginShell = "/usr/bin/fish"
	c := byName(Run(in), "shell plugin")
	if c.Status != Fail || !strings.Contains(c.Hint, "together") || !strings.Contains(c.Hint, "exec fish") {
		t.Fatalf("%+v", c)
	}
}

func TestPluginInheritedFromAnotherShell(t *testing.T) {
	in := base() // version "1" is set
	in.PluginShell, in.PluginShellPID, in.ParentPID = "zsh", "41", 42
	in.LoginShell = "/bin/bash"
	c := byName(Run(in), "shell plugin")
	if c.Status != Warn || !strings.Contains(c.Detail, "inherited from another shell") ||
		!strings.Contains(c.Hint, "cli-agent.plugin.bash") {
		t.Fatalf("%+v", c)
	}
	in.ParentPID = 41 // same shell: loaded
	if c := byName(Run(in), "shell plugin"); c.Status != Pass {
		t.Fatalf("%+v", c)
	}
	in.PluginShellPID = "" // an older plugin: today's behaviour
	in.ParentPID = 42
	if c := byName(Run(in), "shell plugin"); c.Status != Pass {
		t.Fatalf("%+v", c)
	}
}
