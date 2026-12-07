package config

import (
	"os"
	"path/filepath"
	"runtime"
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

func TestPathFor(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cases := []struct {
		name, goos string
		env        map[string]string
		want       string
		wantErr    bool
	}{
		{"override", "linux", map[string]string{"CLI_AGENT_CONFIG": "/x/c.toml", "HOME": "/h"}, "/x/c.toml", false},
		{"linux xdg", "linux", map[string]string{"XDG_CONFIG_HOME": "/xdg", "HOME": "/h"}, filepath.Join("/xdg", "cli-agent", "config.toml"), false},
		{"linux home", "linux", map[string]string{"HOME": "/h"}, filepath.Join("/h", ".config", "cli-agent", "config.toml"), false},
		{"darwin home uses .config", "darwin", map[string]string{"HOME": "/Users/u"}, filepath.Join("/Users/u", ".config", "cli-agent", "config.toml"), false},
		{"darwin xdg", "darwin", map[string]string{"XDG_CONFIG_HOME": "/xdg", "HOME": "/Users/u"}, filepath.Join("/xdg", "cli-agent", "config.toml"), false},
		{"windows appdata", "windows", map[string]string{"APPDATA": `C:\Users\u\AppData\Roaming`}, filepath.Join(`C:\Users\u\AppData\Roaming`, "cli-agent", "config.toml"), false},
		{"windows no appdata", "windows", map[string]string{}, "", true},
		{"linux no home", "linux", map[string]string{}, "", true},
	}
	for _, c := range cases {
		got, err := pathFor(c.goos, env(c.env))
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("%s: got %q err=%v want %q wantErr=%v", c.name, got, err, c.want, c.wantErr)
		}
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

func isValueErr(t *testing.T, err error) {
	t.Helper()
	if err == nil || !IsValueError(err) {
		t.Fatalf("want ValueError, got %v", err)
	}
}

func TestSetNeverWritesSchemaInvalidFile(t *testing.T) {
	for _, kv := range [][2]string{{"context", "foo"}, {"default_mode", "x"}} {
		body := "default_backend = \"codex\"\n"
		p := write(t, body)
		isValueErr(t, Set(p, kv[0], kv[1]))
		if b, _ := os.ReadFile(p); string(b) != body {
			t.Errorf("%s: file changed: %q", kv[0], b)
		}
	}
}

func TestSetPreservesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.toml")
	link := filepath.Join(dir, "link.toml")
	os.WriteFile(target, []byte("a = 'b'\n"), 0o600)
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	if err := Set(link, "default_backend", "codex"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was replaced")
	}
	if b, _ := os.ReadFile(target); !strings.Contains(string(b), "codex") {
		t.Fatalf("target not updated: %s", b)
	}
}

func TestSetPreservesModeAndNewFileIs0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix file modes: not supported on Windows")
	}
	dir := t.TempDir()
	old := filepath.Join(dir, "old.toml")
	os.WriteFile(old, []byte("a = 'b'\n"), 0o600)
	if err := Set(old, "default_backend", "codex"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(old); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
	nw := filepath.Join(dir, "new", "c.toml")
	if err := Set(nw, "default_backend", "codex"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(nw); fi.Mode().Perm() != 0o600 {
		t.Fatalf("new mode %v", fi.Mode().Perm())
	}
	// a 0644 file stays 0644
	o2 := write(t, "a = 'b'\n")
	Set(o2, "default_backend", "codex")
	if fi, _ := os.Stat(o2); fi.Mode().Perm() != 0o644 {
		t.Fatalf("0644 became %v", fi.Mode().Perm())
	}
}

func TestMalformedKeysAreValueErrors(t *testing.T) {
	p := write(t, "default_backend='claude'\n")
	for _, k := range []string{"a..b", ".x", "x.", ""} {
		_, _, err := Get(p, k)
		isValueErr(t, err)
		isValueErr(t, Set(p, k, "v"))
	}
	isValueErr(t, Set(p, "default_backend.x", "1"))
}

func TestGetDefaultModeIsEmptyTable(t *testing.T) {
	v, ok, err := Get(write(t, ""), "default_mode")
	if err != nil || !ok || v != "" {
		t.Fatalf("v=%q ok=%v err=%v", v, ok, err)
	}
}

func TestGetContextMergesDefaultsWithPartialTable(t *testing.T) {
	p := write(t, "[context]\nmax_lines = 10\n")
	v, ok, err := Get(p, "context.max_bytes")
	if err != nil || !ok || v != "8192" {
		t.Fatalf("v=%q ok=%v err=%v", v, ok, err)
	}
	v, _, _ = Get(p, "context")
	for _, w := range []string{"max_lines = 10", "max_bytes = 8192", "enabled = true"} {
		if !strings.Contains(v, w) {
			t.Errorf("context missing %q: %s", w, v)
		}
	}
}

func TestGetFormatsArraysTOMLStyle(t *testing.T) {
	v, ok, err := Get(write(t, "tags = ['a', 'b']\nnums = [1, 2]\n"), "tags")
	if err != nil || !ok || v != `["a", "b"]` {
		t.Fatalf("v=%q err=%v", v, err)
	}
	if v, _, _ := Get(write(t, "nums = [1, 2]\n"), "nums"); v != "[1, 2]" {
		t.Fatalf("nums=%q", v)
	}
}

func TestSetUnknownKeyKeepsExistingIntAndBoolType(t *testing.T) {
	p := write(t, "n = 3\nflag = false\n")
	if err := Set(p, "n", "4"); err != nil {
		t.Fatal(err)
	}
	if err := Set(p, "flag", "true"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "n = 4") || !strings.Contains(string(b), "flag = true") {
		t.Fatalf("%s", b)
	}
	isValueErr(t, Set(p, "n", "four"))
}

func TestBoolParsingStrict(t *testing.T) {
	p := write(t, "")
	for _, v := range []string{"1", "t", "T", "TRUE", "True", "yes", ""} {
		isValueErr(t, Set(p, "allow_dangerous_modes", v))
	}
	if err := Set(p, "allow_dangerous_modes", "false"); err != nil {
		t.Fatal(err)
	}
}

func TestNegativeContextLimitsRejected(t *testing.T) {
	p := write(t, "")
	isValueErr(t, Set(p, "context.max_lines", "-1"))
	isValueErr(t, Set(p, "context.max_bytes", "-5"))
	if _, err := os.Stat(p); err == nil {
		t.Fatal("file written")
	}
}

func TestZeroContextLimitsRejected(t *testing.T) {
	p := write(t, "")
	isValueErr(t, Set(p, "context.max_lines", "0"))
	isValueErr(t, Set(p, "context.max_bytes", "0"))
	if _, err := os.Stat(p); err == nil {
		t.Fatal("file written")
	}
	for _, body := range []string{"[context]\nmax_lines = 0\n", "[context]\nmax_bytes = 0\n", "[context]\nmax_lines = -3\n"} {
		if _, err := Load(write(t, body)); err == nil || !strings.Contains(err.Error(), "context.max_") {
			t.Errorf("Load(%q) err = %v", body, err)
		}
	}
}

func TestDaemonAndClaudeDefaults(t *testing.T) {
	c, err := Load(write(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if c.Daemon.IdleMinutes != 10 || !c.Backends.Claude.MCP || c.Backends.Claude.Model != "" {
		t.Fatalf("%+v", c)
	}
}

func TestDaemonAndClaudeFromFile(t *testing.T) {
	c, err := Load(write(t, "[daemon]\nidle_minutes=3\n[backends.claude]\nmcp=false\nmodel='haiku'\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Daemon.IdleMinutes != 3 || c.Backends.Claude.MCP || c.Backends.Claude.Model != "haiku" {
		t.Fatalf("%+v", c)
	}
}

func TestColdCacheNoteKey(t *testing.T) {
	c, err := Load(write(t, ""))
	if err != nil || c.Render.ColdCacheNote != 2000 {
		t.Fatalf("default: %+v %v", c, err)
	}
	c, err = Load(write(t, "[render]\ncold_cache_note=0\n"))
	if err != nil || c.Render.ColdCacheNote != 0 {
		t.Fatalf("0 must be allowed (off): %+v %v", c, err)
	}
	if _, err := Load(write(t, "[render]\ncold_cache_note=-1\n")); err == nil || !strings.Contains(err.Error(), "render.cold_cache_note") {
		t.Fatalf("negative accepted: %v", err)
	}
	p := write(t, "")
	if v, ok, _ := Get(p, "render.cold_cache_note"); !ok || v != "2000" {
		t.Fatalf("get default %q %v", v, ok)
	}
	if err := Set(p, "render.cold_cache_note", "-5"); err == nil || !IsValueError(err) {
		t.Fatalf("Set -5: %v", err)
	}
	if err := Set(p, "render.cold_cache_note", "abc"); err == nil || !IsValueError(err) {
		t.Fatalf("Set abc: %v", err)
	}
	if err := Set(p, "render.cold_cache_note", "0"); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := Get(p, "render.cold_cache_note"); v != "0" {
		t.Fatalf("got %q", v)
	}
}

func TestIdleMinutesValidation(t *testing.T) {
	if _, err := Load(write(t, "[daemon]\nidle_minutes=0\n")); err == nil || !strings.Contains(err.Error(), "daemon.idle_minutes") {
		t.Fatalf("err=%v", err)
	}
	p := write(t, "")
	if err := Set(p, "daemon.idle_minutes", "0"); err == nil || !IsValueError(err) {
		t.Fatalf("Set 0: %v", err)
	}
	if err := Set(p, "daemon.idle_minutes", "5"); err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := Get(p, "backends.claude.mcp"); !ok || v != "true" {
		t.Fatalf("mcp=%q ok=%v", v, ok)
	}
	if err := Set(p, "backends.claude.mcp", "false"); err != nil {
		t.Fatal(err)
	}
	if err := Set(p, "backends.claude.model", "sonnet"); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil || c.Daemon.IdleMinutes != 5 || c.Backends.Claude.MCP || c.Backends.Claude.Model != "sonnet" {
		t.Fatalf("%+v err=%v", c, err)
	}
}
