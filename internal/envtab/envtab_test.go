package envtab

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func skipWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("unix shells and modes")
	}
}

// awkward values survive a round trip through sh: the file is sourced and
// each value printed back exactly.
func TestRoundTripThroughSh(t *testing.T) {
	skipWindows(t)
	vals := map[string]string{
		"A_PLAIN":   "hello",
		"A_EMPTY":   "",
		"A_SPACES":  "  two  spaces  ",
		"A_NEWLINE": "line1\nline2\n",
		"A_SQUOTE":  "it's 'quoted'",
		"A_DQUOTE":  `say "hi"`,
		"A_DOLLAR":  "$HOME ${PATH} $(id) `id`",
		"A_BSLASH":  `back\slash\\ and \n`,
		"A_MIXED":   "'\"$\\\n\t;&|<>*?~#!",
		"A_EQUALS":  "a=b=c",
		"A_UNICODE": "héllo ✓",
	}
	var env []string
	for k, v := range vals {
		env = append(env, k+"="+v)
	}
	dir := filepath.Join(t.TempDir(), "env")
	path, err := Write(dir, "123:/dev/pts/9", env)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range vals {
		cmd := exec.Command("/bin/sh", "-c", `. "$1" && printf '%s' "$`+k+`"`, "sh", path)
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		if string(out) != want {
			t.Errorf("%s = %q, want %q", k, out, want)
		}
	}
	// and they are exported
	cmd := exec.Command("/bin/sh", "-c", `. "$1" && env`, "sh", path)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	out, _ := cmd.Output()
	if !bytes.Contains(out, []byte("A_PLAIN=hello\n")) {
		t.Errorf("not exported: %s", out)
	}
}

func TestVolatileAndInvalidNamesLeftOut(t *testing.T) {
	env := []string{
		"KEEP=1", "PATH=/bin",
		"PWD=/x", "OLDPWD=/y", "SHLVL=2", "_=/usr/bin/env", "TERM=xterm", "COLUMNS=80", "LINES=24",
		"TMUX_PANE=%1", "WINDOWID=1", "KITTY_WINDOW_ID=2", "TERM_SESSION_ID=x", "ITERM_SESSION_ID=y",
		"SSH_TTY=/dev/pts/1", "GHOSTTY_RESOURCES_DIR=/g", "WEZTERM_PANE=3", "ZLE_LINE=1",
		"CLI_AGENT_TAB=1:/dev/pts/1", "CLI_AGENT_LAST_CMD=secret", "CLI_AGENT_IN_TURN=1",
		"UID=1000", "EUID=1000", "PPID=1", "SHELLOPTS=x", "BASHOPTS=y", "USERNAME=u",
		"BASH_FUNC_f%%=() { :; }", "1BAD=x", "WITH-DASH=x", "=x", "NOEQUALS",
	}
	got := string(Render(env))
	want := "# names: KEEP PATH\nexport KEEP='1'\nexport PATH='/bin'\n"
	if got != want {
		t.Fatalf("Render:\n%s\nwant:\n%s", got, want)
	}
}

// bash's own variables are never recorded and never unset: they change on
// their own between invocations, and assigning them acts on the shell (an
// exported BASH_ALIASES or DIRSTACK turns into an array with junk in it, and
// BASH_VERSINFO, BASHOPTS, SHELLOPTS, UID, EUID and PPID are read-only).
func TestBashSpecialVariablesLeftOut(t *testing.T) {
	names := []string{
		// BASH_* bookkeeping
		"BASH", "BASH_VERSION", "BASH_SUBSHELL", "BASH_COMMAND", "BASH_EXECUTION_STRING",
		"BASH_REMATCH", "BASH_LINENO", "BASH_SOURCE", "BASH_ARGV", "BASH_ARGC",
		"BASH_ALIASES", "BASH_CMDS", "BASH_LOADABLES_PATH", "BASH_MONOSECONDS",
		"FUNCNAME", "PIPESTATUS", "DIRSTACK",
		// completion and line-editor state
		"COMP_LINE", "COMP_POINT", "COMP_KEY", "COMP_TYPE", "COMP_WORDS", "COMP_CWORD",
		"COMP_WORDBREAKS", "COMPREPLY",
		"READLINE_LINE", "READLINE_POINT", "READLINE_MARK",
	}
	for _, n := range names {
		if got := string(Render([]string{n + "=x", "KEEP=1"})); got != "# names: KEEP\nexport KEEP='1'\n" {
			t.Errorf("%s recorded: %q", n, got)
		}
		if got := Unsets([]string{n + "=x", "OTHER=1"}, Render([]string{"OTHER=1"})); got != nil {
			t.Errorf("%s unset: %v", n, got)
		}
	}
	// A user's own bash settings are not bookkeeping: they stay recorded.
	for _, n := range []string{"BASH_ENV", "BASH_COMPAT", "BASH_XTRACEFD"} {
		if got := string(Render([]string{n + "=x"})); got != "# names: "+n+"\nexport "+n+"='x'\n" {
			t.Errorf("%s dropped: %q", n, got)
		}
	}
}

func TestRenderIsSorted(t *testing.T) {
	if got := string(Render([]string{"B=2", "A=1"})); got != "# names: A B\nexport A='1'\nexport B='2'\n" {
		t.Fatalf("%q", got)
	}
}

func TestModes(t *testing.T) {
	skipWindows(t)
	dir := filepath.Join(t.TempDir(), "env")
	if err := os.MkdirAll(dir, 0o755); err != nil { // an existing, too open folder
		t.Fatal(err)
	}
	path, err := Write(dir, "1:", []string{"A=1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := Activate(dir, path); err != nil {
		t.Fatal(err)
	}
	settings, err := WriteSettings(dir, "/bin/cli-agent")
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode().Perm())
	}
	for _, p := range []string{path, Current(dir), settings} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", p, fi.Mode().Perm(), err)
		}
	}
}

func TestSymlinkFolderRefused(t *testing.T) {
	skipWindows(t)
	base := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(base, "env")); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(filepath.Join(base, "env"), "1:", []string{"A=1"}); err == nil {
		t.Fatal("a symlinked env folder must be refused")
	}
}

func TestTabNames(t *testing.T) {
	for id, want := range map[string]string{
		"123:/dev/pts/9":  "tab-123-dev_pts_9.sh",
		"123:":            "tab-123.sh",
		"77:/dev/ttys004": "tab-77-dev_ttys004.sh",
		"9:../../x y":     "tab-9-.._.._x_y.sh",
	} {
		if got, ok := TabFile(id); !ok || got != want {
			t.Errorf("TabFile(%q) = %q %v, want %q", id, got, ok, want)
		}
	}
	for _, id := range []string{"", "abc:/dev/pts/1", ":x", "-1:x", "0:x", "12"} {
		if got, ok := TabFile(id); ok {
			t.Errorf("TabFile(%q) = %q, want invalid", id, got)
		}
	}
}

// A tab whose shell process is gone is deleted at the next write; other
// files (current.sh, settings) are kept.
func TestPrune(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "env")
	old := alive
	t.Cleanup(func() { alive = old })
	alive = func(int) bool { return true }
	for _, id := range []string{"100:/dev/pts/1", "200:/dev/pts/2", "300:"} {
		if _, err := Write(dir, id, []string{"A=1"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(Current(dir), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	alive = func(pid int) bool { return pid == 200 || pid == 400 }
	if _, err := Write(dir, "400:", []string{"A=1"}); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dir)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	got := strings.Join(names, " ")
	if got != "current.sh tab-200-dev_pts_2.sh tab-400.sh" {
		t.Fatalf("left: %s", got)
	}
}

func TestAliveSelf(t *testing.T) {
	skipWindows(t)
	if !alive(os.Getpid()) {
		t.Fatal("our own pid is alive")
	}
}

// current.sh is a copy of the sending tab's file, replaced by rename (a
// reader sees the old or the new file, never a partial one).
func TestActivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "env")
	a, _ := Write(dir, "1:", []string{"X=one"})
	b, _ := Write(dir, "2:", []string{"X=two"})
	if err := Activate(dir, a); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(Current(dir)); string(got) != "# names: X\nexport X='one'\n" {
		t.Fatalf("%q", got)
	}
	if runtime.GOOS != "windows" {
		fi1, _ := os.Stat(Current(dir))
		if err := Activate(dir, b); err != nil {
			t.Fatal(err)
		}
		fi2, _ := os.Stat(Current(dir))
		if os.SameFile(fi1, fi2) {
			t.Error("current.sh was rewritten in place, not replaced")
		}
	} else if err := Activate(dir, b); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(Current(dir)); string(got) != "# names: X\nexport X='two'\n" {
		t.Fatalf("%q", got)
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".tmp") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}
	if err := Activate(dir, filepath.Join(dir, "tab-9.sh")); err == nil {
		t.Error("a missing tab file must fail")
	}
}

func TestSettingsJSON(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "env it's")
	p, err := WriteSettings(dir, "/opt/my bin/cli-agent")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	want := `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":` +
		jsonString(HookCommand("/opt/my bin/cli-agent", Current(dir))) + `}]}]}}` + "\n"
	if string(b) != want {
		t.Fatalf("settings:\n%s\nwant:\n%s", b, want)
	}
	if hc := HookCommand("/opt/my bin/cli-agent", "/s/it's/current.sh"); hc != `'/opt/my bin/cli-agent' hook bash-env '/s/it'\''s/current.sh'` {
		t.Fatalf("hook command %s", hc)
	}
	// written again only when it changes
	fi1, _ := os.Stat(p)
	if _, err := WriteSettings(dir, "/opt/my bin/cli-agent"); err != nil {
		t.Fatal(err)
	}
	fi2, _ := os.Stat(p)
	if runtime.GOOS != "windows" && !os.SameFile(fi1, fi2) {
		t.Error("unchanged settings were rewritten")
	}
}

func jsonString(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

// the real prefix must unset in zsh as well as bash: `command unset` looks
// for an external program under zsh and unsets nothing.
func TestPrefixUnsetsUnderRealShells(t *testing.T) {
	skipWindows(t)
	path, err := Write(filepath.Join(t.TempDir(), "env"), "9:/dev/pts/1", []string{"TAB_OWN=mine"})
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range [][]string{{"zsh", "-fc"}, {"bash", "-c"}} {
		t.Run(sh[0], func(t *testing.T) {
			bin, err := exec.LookPath(sh[0])
			if err != nil {
				t.Skip(sh[0] + " not installed")
			}
			cmd := exec.Command(bin, sh[1], Prefix(path, []string{"X"})+`echo "${X-unset} ${TAB_OWN-missing}"`)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "X=leaked"}
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(string(out)); got != "unset mine" {
				t.Errorf("got %q, want %q", got, "unset mine")
			}
		})
	}
}

func TestPrefix(t *testing.T) {
	if got := Prefix("/s/env/current.sh", nil); got != `. '/s/env/current.sh' >/dev/null 2>&1; ` {
		t.Fatalf("%q", got)
	}
}
