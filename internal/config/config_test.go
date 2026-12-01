package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "sub", "config.toml")
	if body != "" {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestPathHonoursEnv(t *testing.T) {
	p, err := Path(func(k string) string {
		if k == "CLI_AGENT_CONFIG" {
			return "/x/c.toml"
		}
		return ""
	})
	if err != nil || p != "/x/c.toml" {
		t.Fatalf("p=%q err=%v", p, err)
	}
}

func TestPathDefaultsToUserConfigDir(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	p, err := Path(func(string) string { return "" })
	if err != nil || p != "/xdg/cli-agent/config.toml" {
		t.Fatalf("p=%q err=%v", p, err)
	}
}

func TestDefaultsWhenNoFile(t *testing.T) {
	c, err := Load(write(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if c.DefaultBackend != "claude" || c.AllowDangerousModes || !c.Context.Enabled ||
		c.Context.MaxLines != 50 || c.Context.MaxBytes != 8192 || len(c.DefaultMode) != 0 {
		t.Fatalf("%+v", c)
	}
}

func TestFileOverridesDefaults(t *testing.T) {
	c, err := Load(write(t, "default_backend='codex'\nallow_dangerous_modes=true\n[default_mode]\nclaude='plan'\n[context]\nmax_lines=10\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.DefaultBackend != "codex" || !c.AllowDangerousModes || c.DefaultMode["claude"] != "plan" ||
		c.Context.MaxLines != 10 || c.Context.MaxBytes != 8192 || !c.Context.Enabled {
		t.Fatalf("%+v", c)
	}
}

func TestMalformedNamesFileAndLine(t *testing.T) {
	p := write(t, "default_backend = 'ok'\nbroken = = 1\n")
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("err=%v", err)
	}
}

func TestGetDefaultAndOverrideAndDotted(t *testing.T) {
	p := write(t, "[default_mode]\nclaude='plan'\n")
	for key, want := range map[string]string{
		"default_backend":     "claude",
		"default_mode.claude": "plan",
		"context.max_lines":   "50",
		"context.enabled":     "true",
	} {
		got, ok, err := Get(p, key)
		if err != nil || !ok || got != want {
			t.Errorf("%s: got %q ok=%v err=%v want %q", key, got, ok, err, want)
		}
	}
}

func TestGetMissing(t *testing.T) {
	_, ok, err := Get(write(t, ""), "nope.key")
	if err != nil || ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestSetCreatesFileAndTypes(t *testing.T) {
	p := write(t, "")
	for k, v := range map[string]string{"context.max_lines": "7", "allow_dangerous_modes": "true", "default_mode.claude": "plan"} {
		if err := Set(p, k, v); err != nil {
			t.Fatalf("%s: %v", k, err)
		}
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Context.MaxLines != 7 || !c.AllowDangerousModes || c.DefaultMode["claude"] != "plan" {
		t.Fatalf("%+v", c)
	}
}

func TestSetKeepsUnknownKeysAndOtherValues(t *testing.T) {
	p := write(t, "mystery = 'x'\n[backends.custom]\ncommand = 'foo {prompt}'\n[context]\nmax_bytes = 99\n")
	if err := Set(p, "context.max_lines", "5"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	s := string(b)
	for _, want := range []string{"mystery", "backends", "foo {prompt}", "max_bytes = 99", "max_lines = 5"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
}

func TestSetRejectsBadTypedValue(t *testing.T) {
	p := write(t, "")
	if err := Set(p, "context.max_lines", "lots"); err == nil {
		t.Fatal("want error for non-int")
	}
	if err := Set(p, "allow_dangerous_modes", "maybe"); err == nil {
		t.Fatal("want error for non-bool")
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("file must not be written on error")
	}
}

func TestSetUnknownKeyIsString(t *testing.T) {
	p := write(t, "")
	if err := Set(p, "extra.flag", "true"); err != nil {
		t.Fatal(err)
	}
	v, _, _ := Get(p, "extra.flag")
	b, _ := os.ReadFile(p)
	if v != "true" || !strings.Contains(string(b), `flag = "true"`) {
		t.Fatalf("v=%q file=%s", v, b)
	}
}

func TestSetThroughNonTableFails(t *testing.T) {
	p := write(t, "default_backend='claude'\n")
	if err := Set(p, "default_backend.x", "1"); err == nil {
		t.Fatal("want error")
	}
}

func TestSetOnMalformedFileErrors(t *testing.T) {
	p := write(t, "= =\n")
	if err := Set(p, "default_backend", "codex"); err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("err=%v", err)
	}
}
