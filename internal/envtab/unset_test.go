package envtab

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Render starts with one header line naming every exported variable, so the
// hook learns the names without parsing values.
func TestRenderHeaderNames(t *testing.T) {
	got := string(Render([]string{"B=2", "A=1", "PWD=/x", "_=y", "1BAD=z"}))
	if want := "# names: A B\nexport A='1'\nexport B='2'\n"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	if got := string(Render(nil)); got != "# names:\n" {
		t.Fatalf("empty: %q", got)
	}
}

// A value can hold anything, including lines that look like the header or
// like an export: only the first line counts.
func TestNamesOnlyFromHeader(t *testing.T) {
	b := Render([]string{"A=x\n# names: EVIL\nexport EVIL2='1'", "B=1"})
	names, kind := parseCurrent(b)
	if kind != kindRecorded || !reflect.DeepEqual(names, []string{"A", "B"}) {
		t.Fatalf("%v %v", names, kind)
	}
}

func TestUnsetsRecorded(t *testing.T) {
	tab := Render([]string{"A=1", "B=2", "PATH=/bin"})
	environ := []string{
		"A=1", "C=3", "AWS_PROFILE=prod", "PATH=/x", // A, PATH are the tab's
		"HOME=/h", "USER=u", "LOGNAME=u", "SHELL=/bin/zsh", "TMPDIR=/t", "TERM=xterm",
		"CLAUDECODE=1", "CLAUDE_CODE_ENTRYPOINT=cli", "CLI_AGENT_IN_TURN=1", "CLI_AGENT_TAB=1:",
		"PWD=/p", "OLDPWD=/o", "SHLVL=2", "_=/bin/x", "TMUX_PANE=%1", "UID=1000", "SHELLOPTS=x",
		"1BAD=x", "BASH_FUNC_f%%=() { :; }", "WITH-DASH=1", "NOEQUALS", "=x", "C=dup",
	}
	got := Unsets(environ, tab)
	if want := []string{"AWS_PROFILE", "C"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

func TestUnsetsNeutralKeepsBaseline(t *testing.T) {
	environ := []string{
		"PATH=/x", "HOME=/h", "USER=u", "LOGNAME=u", "SHELL=/bin/zsh", "LANG=C", "LC_ALL=C", "LC_CTYPE=C",
		"TERM=x", "TMPDIR=/t", "AWS_PROFILE=prod", "CLAUDECODE=1", "KUBECONFIG=/k", "EDITOR=vi",
	}
	got := Unsets(environ, Neutral())
	if want := []string{"AWS_PROFILE", "EDITOR", "KUBECONFIG"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

// Without a recognisable file nothing is unset (today's behaviour).
func TestUnsetsUnknownFileUnsetsNothing(t *testing.T) {
	for _, b := range [][]byte{nil, {}, []byte("export A='1'\n"), []byte("garbage"), []byte("\n# names: A\n")} {
		if got := Unsets([]string{"A=1", "Z=2"}, b); got != nil {
			t.Errorf("%q: %v", b, got)
		}
	}
}

func TestPrefixWithUnsets(t *testing.T) {
	if got := Prefix("/s/c.sh", nil); got != `. '/s/c.sh' >/dev/null 2>&1; ` {
		t.Fatalf("%q", got)
	}
	want := `builtin unset -v A B 2>/dev/null; . '/s/c.sh' >/dev/null 2>&1; `
	if got := Prefix("/s/c.sh", []string{"A", "B"}); got != want {
		t.Fatalf("%q", got)
	}
}

func TestActivateNeutral(t *testing.T) {
	skipWindows(t)
	dir := filepath.Join(t.TempDir(), "env")
	if _, err := Write(dir, "1:", []string{"A=1"}); err != nil {
		t.Fatal(err)
	}
	if err := ActivateNeutral(dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(Current(dir))
	if err != nil || !bytes.Equal(b, Neutral()) {
		t.Fatalf("%q %v", b, err)
	}
	if fi, _ := os.Stat(Current(dir)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
	if strings.Contains(string(b), "export") {
		t.Fatal("the neutral file exports something")
	}
	if out, err := exec.Command("sh", "-c", ". '"+Current(dir)+"'; echo ok").CombinedOutput(); err != nil || string(out) != "ok\n" {
		t.Fatalf("%q %v", out, err)
	}
}

// A planted symlink at the tab file or current.sh is replaced, not followed:
// what it points to stays as it was.
func TestSymlinksNotFollowed(t *testing.T) {
	skipWindows(t)
	dir := filepath.Join(t.TempDir(), "env")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	tabName, _ := TabFile("5:")
	for _, name := range []string{tabName, CurrentName} {
		if err := os.Symlink(victim, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	tab, err := Write(dir, "5:", []string{"A=1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := Activate(dir, tab); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(Current(dir)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, Current(dir)); err != nil {
		t.Fatal(err)
	}
	if err := ActivateNeutral(dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "precious" {
		t.Fatalf("the target was written: %q", b)
	}
	for _, p := range []string{tab, Current(dir)} {
		if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
			t.Fatalf("%s is not a regular file now: %v %v", p, fi, err)
		}
	}
}

// Render's output, sourced by bash, restores what zsh exported: quotes,
// newlines, $, backticks, backslashes and unicode.
func TestZshToBashRoundTrip(t *testing.T) {
	skipWindows(t)
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("no zsh")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	script := `export RT_QUOTE=$'it\'s "q"' RT_NL=$'a\nb\n\nc\n' RT_DOLLAR='$HOME ${X} $(id)' ` +
		"RT_TICK='`id` `' " + `RT_BS='a\b\\c\n' RT_UNI='héllo ✓ 日本' RT_EMPTY= RT_EQ='a=b'; env -0`
	zcmd := exec.Command(zsh, "-fc", script)
	zcmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := zcmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var env []string
	want := map[string]string{}
	for _, kv := range strings.Split(string(out), "\x00") {
		if strings.HasPrefix(kv, "RT_") {
			env = append(env, kv)
			k, v, _ := strings.Cut(kv, "=")
			want[k] = v
		}
	}
	if len(want) != 8 {
		t.Fatalf("zsh exported %d of 8 test variables", len(want))
	}
	f := filepath.Join(t.TempDir(), "tab.sh")
	if err := os.WriteFile(f, Render(env), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bash, "--norc", "--noprofile", "-c", `. "$1"; env -0`, "bash", f)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	got, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]string{}
	for _, kv := range strings.Split(string(got), "\x00") {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "RT_") {
			have[k] = v
		}
	}
	if !reflect.DeepEqual(have, want) {
		t.Fatalf("bash saw\n%q\nzsh exported\n%q", have, want)
	}
}
