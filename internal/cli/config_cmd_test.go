package cli

import (
	"bytes"
	"os"
	"path/filepath"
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
		Exec: func(name string, args ...string) error { c.ran = append([]string{name}, args...); return nil },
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

func TestConfigEditRunsEditor(t *testing.T) {
	c := newCfgEnv(t, "", map[string]string{"EDITOR": "myed"})
	if code := c.run("edit"); code != 0 || len(c.ran) != 2 || c.ran[0] != "myed" || c.ran[1] != c.path {
		t.Fatalf("code=%d ran=%v", code, c.ran)
	}
}

func TestConfigEditWithoutEditorFallsBackToVi(t *testing.T) {
	c := newCfgEnv(t, "", nil)
	c.run("edit")
	if len(c.ran) == 0 || c.ran[0] != "vi" {
		t.Fatalf("ran=%v", c.ran)
	}
}
