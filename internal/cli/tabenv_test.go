//go:build !windows

package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/envtab"
)

// settingsArg is the value after --settings in argv ("" when absent).
func settingsArg(argv []string) string {
	if i := slices.Index(argv, "--settings"); i >= 0 && i+1 < len(argv) {
		return argv[i+1]
	}
	return ""
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Main session: the warm process gets --settings with only the Bash hook
// (running this binary); each ask records its tab and makes it current.sh;
// a tab with another environment reuses the same process.
func TestMainScopeTabEnvironment(t *testing.T) {
	w := newWarmEnv(t, "t1,t2")
	t.Setenv("TABENV_PROBE", "one 'quoted' $x")
	b := w.bgWith(map[string]string{"CLI_AGENT_TAB": "4242:/dev/pts/7"}, "ask", "--mode", "manual", "--", "one")
	if rc := b.wait(t, "ask one"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, b.err.String())
	}
	dir := filepath.Join(w.state, "cli-agent", "env")
	sp := w.spawns()
	if len(sp) != 1 || settingsArg(sp[0].Argv) != w.settings() {
		t.Fatalf("spawns %+v, want --settings %s", sp, w.settings())
	}
	exe, _ := os.Executable()
	want := `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":` +
		jsonQuote(envtab.HookCommand(exe, envtab.Current(dir))) + `}]}]}}` + "\n"
	if got := readFile(t, w.settings()); got != want {
		t.Fatalf("settings\n%s\nwant\n%s", got, want)
	}
	tab := readFile(t, filepath.Join(dir, "tab-4242-dev_pts_7.sh"))
	if !strings.Contains(tab, `export TABENV_PROBE='one '\''quoted'\'' $x'`+"\n") || strings.Contains(tab, "CLI_AGENT_") {
		t.Fatalf("tab file:\n%s", tab)
	}
	if cur := readFile(t, envtab.Current(dir)); cur != tab {
		t.Fatal("current.sh is not the sending tab's file")
	}

	// another tab, another value: same process, current.sh follows
	t.Setenv("TABENV_PROBE", "two")
	b = w.bgWith(map[string]string{"CLI_AGENT_TAB": "4343:/dev/pts/8"}, "ask", "--mode", "manual", "--", "two")
	if rc := b.wait(t, "ask two"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, b.err.String())
	}
	if n := len(w.spawns()); n != 1 {
		t.Fatalf("spawns=%d: an env change restarted the main process", n)
	}
	if cur := readFile(t, envtab.Current(dir)); !strings.Contains(cur, "export TABENV_PROBE='two'\n") {
		t.Fatalf("current.sh:\n%s", cur)
	}
	if strings.Contains(b.out.String()+b.err.String(), "TABENV_PROBE") {
		t.Fatal("an env value was printed")
	}
}

// Folder scope: no hook, nothing recorded (M1's behaviour).
func TestFolderScopeNoTabEnvironment(t *testing.T) {
	w := newWarmEnv(t, "t1")
	w.folderScope(t)
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	if sp := w.spawns(); len(sp) != 1 || settingsArg(sp[0].Argv) != "" {
		t.Fatalf("spawns %+v", sp)
	}
	if _, err := os.Stat(filepath.Join(w.state, "cli-agent", "env")); err == nil {
		t.Fatal("folder scope recorded an environment")
	}
}

// The cold path of the main session gets the same hook, and its turn's
// environment is recorded too.
func TestColdMainScopeHasSettings(t *testing.T) {
	a := newAskEnv(t)
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	c := a.calls(t)
	dir := filepath.Join(a.state, "cli-agent", "env")
	if len(c) != 1 || settingsArg(c[0].Argv) != filepath.Join(dir, envtab.SettingsName) {
		t.Fatalf("calls %+v", c)
	}
	if _, err := os.Stat(envtab.Current(dir)); err != nil {
		t.Fatal(err)
	}
}

func jsonQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}
