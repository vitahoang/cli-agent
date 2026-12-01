package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type cfgEnv struct {
	path string
	out  bytes.Buffer
	err  bytes.Buffer
	env  Env
	ran  []string
}

func newCfgEnv(t *testing.T, body string, extra map[string]string) *cfgEnv {
	t.Helper()
	c := &cfgEnv{path: filepath.Join(t.TempDir(), "d", "config.toml")}
	if body != "" {
		os.MkdirAll(filepath.Dir(c.path), 0o755)
		os.WriteFile(c.path, []byte(body), 0o644)
	}
	c.env = Env{Stdout: &c.out, Stderr: &c.err,
		Getenv: func(k string) string {
			if k == "CLI_AGENT_CONFIG" {
				return c.path
			}
			return extra[k]
		},
		RunInteractive: func(name string, args ...string) error { c.ran = append([]string{name}, args...); return nil },
	}
	return c
}

func (c *cfgEnv) run(args ...string) int {
	c.out.Reset()
	c.err.Reset()
	return NewRoot("dev").Run(append([]string{"config"}, args...), c.env)
}

func TestConfigPath(t *testing.T) {
	c := newCfgEnv(t, "", nil)
	if code := c.run("path"); code != 0 || c.out.String() != c.path+"\n" {
		t.Fatalf("code=%d out=%q", code, c.out.String())
	}
}

func TestConfigGetDefault(t *testing.T) {
	c := newCfgEnv(t, "", nil)
	if code := c.run("get", "default_backend"); code != 0 || c.out.String() != "claude\n" {
		t.Fatalf("code=%d out=%q", code, c.out.String())
	}
}

func TestConfigGetMissingExits2(t *testing.T) {
	c := newCfgEnv(t, "", nil)
	if code := c.run("get", "no.such"); code != 2 || c.out.String() != "" || c.err.Len() == 0 {
		t.Fatalf("code=%d out=%q err=%q", code, c.out.String(), c.err.String())
	}
}

func TestConfigSetThenGetDotted(t *testing.T) {
	c := newCfgEnv(t, "keep = 'me'\n", nil)
	if code := c.run("set", "default_mode.claude", "plan"); code != 0 {
		t.Fatalf("set code=%d err=%q", code, c.err.String())
	}
	if code := c.run("get", "default_mode.claude"); code != 0 || c.out.String() != "plan\n" {
		t.Fatalf("get code=%d out=%q", code, c.out.String())
	}
	if code := c.run("get", "keep"); code != 0 || c.out.String() != "me\n" {
		t.Fatalf("keep lost: %q", c.out.String())
	}
}

func TestConfigSetBadValueExits2(t *testing.T) {
	c := newCfgEnv(t, "", nil)
	if code := c.run("set", "context.max_lines", "abc"); code != 2 || !strings.Contains(c.err.String(), "integer") {
		t.Fatalf("code=%d err=%q", code, c.err.String())
	}
}

func TestConfigSetZeroContextLimitExits2(t *testing.T) {
	c := newCfgEnv(t, "", nil)
	for _, k := range []string{"context.max_lines", "context.max_bytes"} {
		if code := c.run("set", k, "0"); code != 2 || !strings.Contains(c.err.String(), "at least 1") {
			t.Fatalf("%s: code=%d err=%q", k, code, c.err.String())
		}
	}
}

func TestConfigUsageErrorsExit2(t *testing.T) {
	c := newCfgEnv(t, "", nil)
	for _, a := range [][]string{{}, {"bogus"}, {"get"}, {"set", "k"}, {"get", "a", "b"}, {"path", "x"}} {
		if code := c.run(a...); code != 2 {
			t.Errorf("%v: code=%d", a, code)
		}
	}
}

func TestConfigMalformedFileExit1NamesFile(t *testing.T) {
	c := newCfgEnv(t, "x = = 1\n", nil)
	if code := c.run("get", "x"); code != 1 || !strings.Contains(c.err.String(), c.path) {
		t.Fatalf("code=%d err=%q", code, c.err.String())
	}
}

func skipWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix editor invocation")
	}
}

func TestConfigEditRunsEditorViaShell(t *testing.T) {
	skipWindows(t)
	c := newCfgEnv(t, "", map[string]string{"EDITOR": "myed"})
	want := []string{"sh", "-c", `myed "$1"`, "sh", c.path}
	if code := c.run("edit"); code != 0 || strings.Join(c.ran, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("code=%d ran=%q", code, c.ran)
	}
}

func TestConfigEditEditorWithArgs(t *testing.T) {
	skipWindows(t)
	c := newCfgEnv(t, "", map[string]string{"EDITOR": "code -w"})
	c.run("edit")
	want := []string{"sh", "-c", `code -w "$1"`, "sh", c.path}
	if strings.Join(c.ran, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("ran=%q", c.ran)
	}
}

func TestConfigEditPrefersVisualOverEditor(t *testing.T) {
	skipWindows(t)
	c := newCfgEnv(t, "", map[string]string{"EDITOR": "ed1", "VISUAL": "vis"})
	c.run("edit")
	if len(c.ran) < 3 || c.ran[2] != `vis "$1"` {
		t.Fatalf("ran=%q", c.ran)
	}
}

func TestConfigEditWithoutEditorFallsBackToVi(t *testing.T) {
	skipWindows(t)
	c := newCfgEnv(t, "", nil)
	c.run("edit")
	if len(c.ran) < 3 || c.ran[2] != `vi "$1"` {
		t.Fatalf("ran=%q", c.ran)
	}
}

func TestEditorCommandWindowsSplitsFields(t *testing.T) {
	name, args := editorCommand("windows", "code  -w", `C:\c.toml`)
	if name != "code" || strings.Join(args, "|") != `-w|C:\c.toml` {
		t.Fatalf("%q %q", name, args)
	}
	if n, a := editorCommand("windows", "notepad", "p"); n != "notepad" || len(a) != 1 {
		t.Fatalf("%q %q", n, a)
	}
}

func TestDefaultEditorRunnerUsesEnvStdin(t *testing.T) {
	skipWindows(t)
	c := newCfgEnv(t, "", map[string]string{"EDITOR": "cat #"})
	c.env.RunInteractive = nil
	c.env.Stdin = strings.NewReader("from-stdin")
	if code := c.run("edit"); code != 0 || c.out.String() != "from-stdin" {
		t.Fatalf("code=%d out=%q err=%q", code, c.out.String(), c.err.String())
	}
}

func TestConfigBogusSubcommandExits2WithoutResolvablePath(t *testing.T) {
	var out, errb bytes.Buffer
	env := Env{Stdout: &out, Stderr: &errb, Getenv: func(string) string { return "" }}
	for _, a := range [][]string{{"bogus"}, {"get"}, {"get", "a", "b"}} {
		if code := NewRoot("dev").Run(append([]string{"config"}, a...), env); code != 2 {
			t.Errorf("%v: code=%d", a, code)
		}
	}
}

func TestConfigMalformedKeyExits2(t *testing.T) {
	c := newCfgEnv(t, "", nil)
	for _, a := range [][]string{{"get", "a..b"}, {"set", ".x", "1"}, {"set", "default_backend.x", "1"}, {"set", "context", "foo"}} {
		if code := c.run(a...); code != 2 {
			t.Errorf("%v: code=%d err=%q", a, code, c.err.String())
		}
	}
}

func TestConfigGetDefaultModeExits0(t *testing.T) {
	c := newCfgEnv(t, "", nil)
	if code := c.run("get", "default_mode"); code != 0 {
		t.Fatalf("code=%d err=%q", code, c.err.String())
	}
}

func TestConfigSetUsageNotesRewrite(t *testing.T) {
	c := newCfgEnv(t, "", nil)
	c.run("set")
	if !strings.Contains(c.err.String(), "rewrites the file; comments are not preserved") {
		t.Fatalf("%q", c.err.String())
	}
}
