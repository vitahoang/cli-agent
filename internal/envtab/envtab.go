// Package envtab records each terminal tab's environment so one shared warm
// backend process can run every turn's commands with the environment of the
// tab that sent it (spec §12 item 6a, ADR 0005).
//
// Layout, in the env folder ($XDG_STATE_HOME/cli-agent/env, mode 0700):
//
//	tab-<pid>[-<tty>].sh   one per tab: `export K='V'` lines (mode 0600)
//	current.sh             a copy of the tab file of the turn running now
//	claude-settings.json   the --settings file holding the Bash PreToolUse hook
//
// The files hold whatever the shell exported, secrets included: they are
// private, written atomically (temp file + rename), never logged or shown,
// and a tab's file is deleted once its shell process is gone (checked at
// each write).
package envtab

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// CurrentName is the file the hook sources before each Bash command.
const CurrentName = "current.sh"

// SettingsName is the Claude Code --settings file holding the hook.
const SettingsName = "claude-settings.json"

const (
	tabPrefix = "tab-"
	tabSuffix = ".sh"
	tmpPrefix = ".tmp-"
	// tmpMaxAge: a temp file this old was left by a writer that died.
	tmpMaxAge = 10 * time.Minute
)

// Current is the path of current.sh in dir.
func Current(dir string) string { return filepath.Join(dir, CurrentName) }

// volatileEnv and volatileEnvPrefixes are the variables that differ between
// otherwise identical invocations: shell bookkeeping ("_", the last command;
// OLDPWD, PWD, SHLVL), per-terminal or per-pane ids (tmux, kitty, WezTerm,
// iTerm2, Terminal.app, Ghostty, X11 window), SSH connection details, the
// terminal size, zsh's line-editor state, and cli-agent's own variables
// (CLI_AGENT_LAST_CMD and friends, already part of the prompt). They are
// left out of a warm process's fingerprint (ADR 0004) and of the tab files.
// This is the one place to extend.
var (
	volatileEnv = map[string]bool{
		"_": true, "OLDPWD": true, "PWD": true, "SHLVL": true,
		"TMUX_PANE": true, "WINDOWID": true, "KITTY_WINDOW_ID": true,
		"TERM_SESSION_ID": true, "ITERM_SESSION_ID": true,
		"SSH_CONNECTION": true, "SSH_CLIENT": true, "SSH_TTY": true,
		"COLUMNS": true, "LINES": true,
	}
	volatileEnvPrefixes = []string{"CLI_AGENT_", "ZLE_", "GHOSTTY_", "WEZTERM_"}

	// notRecorded are left out of the tab files besides the volatile ones:
	// TERM (a tool call has no terminal; the process's own value is right)
	// and the shell's special variables that are read-only or act when
	// assigned (bash: UID, EUID, PPID, SHELLOPTS, BASHOPTS; zsh: UID, EUID,
	// GID, EGID and USERNAME change the user). Assigning one would print an
	// error or, in a POSIX-mode shell, abort the command.
	//
	// bash's own variables are here too, whatever their version: they change
	// on their own between invocations (BASH_COMMAND, BASH_SUBSHELL,
	// BASH_LINENO, BASH_SOURCE, FUNCNAME, PIPESTATUS, DIRSTACK, BASH_REMATCH,
	// the COMP_* and READLINE_* state of the line editor), they are arrays
	// that an export turns into junk (BASH_ALIASES, BASH_CMDS, DIRSTACK,
	// PIPESTATUS, FUNCNAME, BASH_SOURCE, BASH_REMATCH), or they are read-only
	// (BASH_VERSINFO, BASHOPTS, SHELLOPTS, UID, EUID, PPID, BASHPID on 4.4).
	// A user's own bash settings (BASH_ENV, BASH_COMPAT, BASH_XTRACEFD) are
	// not bookkeeping and stay recorded.
	notRecorded = map[string]bool{
		"TERM": true, "UID": true, "EUID": true, "GID": true, "EGID": true, "PPID": true,
		"USERNAME": true, "SHELLOPTS": true, "BASHOPTS": true, "BASHPID": true,
		"BASH_VERSINFO": true, "BASH_ARGV0": true, "GROUPS": true, "HISTCMD": true,
		"LINENO": true, "RANDOM": true, "SECONDS": true, "SRANDOM": true, "EPOCHSECONDS": true,
		"EPOCHREALTIME": true, "ARGC": true, "ERRNO": true, "TTYIDLE": true,
		"ZSH_SUBSHELL": true, "ZSH_EVAL_CONTEXT": true,
		// bash
		"BASH": true, "BASH_VERSION": true, "BASH_SUBSHELL": true, "BASH_COMMAND": true,
		"BASH_EXECUTION_STRING": true, "BASH_REMATCH": true, "BASH_LINENO": true,
		"BASH_SOURCE": true, "BASH_ARGV": true, "BASH_ARGC": true, "BASH_ALIASES": true,
		"BASH_CMDS": true, "BASH_LOADABLES_PATH": true, "BASH_MONOSECONDS": true,
		"FUNCNAME": true, "PIPESTATUS": true, "DIRSTACK": true,
		"COMP_LINE": true, "COMP_POINT": true, "COMP_KEY": true, "COMP_TYPE": true,
		"COMP_WORDS": true, "COMP_CWORD": true, "COMP_WORDBREAKS": true, "COMPREPLY": true,
		"READLINE_LINE": true, "READLINE_POINT": true, "READLINE_MARK": true,
	}
)

// Volatile reports whether the variable name is volatile (left out of a warm
// process's fingerprint).
func Volatile(name string) bool {
	if volatileEnv[name] {
		return true
	}
	for _, p := range volatileEnvPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// validName: a POSIX shell identifier.
func validName(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		switch {
		case c == '_', c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// Quote quotes s for a POSIX shell: single quotes, each ' written as '\”.
// Nothing inside single quotes is special (newlines, $, `, \ included).
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Render is the tab file for env ("K=V" entries): a first line
// `# names: A B C` listing the variables it exports (how the hook learns the
// names without parsing values, which may contain anything), then sorted
// `export K='V'` lines, without volatile variables, shell specials and names
// that are not shell identifiers.
func Render(env []string) []byte {
	seen := map[string]bool{}
	var names, lines []string
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !validName(k) || Volatile(k) || notRecorded[k] || seen[k] {
			continue
		}
		seen[k] = true
		names = append(names, k)
		lines = append(lines, "export "+k+"="+Quote(v)+"\n")
	}
	slices.Sort(names)
	slices.Sort(lines)
	return []byte(strings.TrimRight(namesPrefix+" "+strings.Join(names, " "), " ") + "\n" + strings.Join(lines, ""))
}

// TabKey is the part of a tab id "<shell pid>:<tty>" that names its files:
// "<pid>" or "<pid>-<tty>". The tty (it may be empty) is reduced to
// [A-Za-z0-9._] so the key is one path element. ok is false for an id
// without a positive pid.
func TabKey(id string) (string, bool) {
	pidS, tty, ok := strings.Cut(id, ":")
	pid, err := strconv.Atoi(pidS)
	if !ok || err != nil || pid <= 0 || strconv.Itoa(pid) != pidS {
		return "", false
	}
	tty = strings.TrimLeft(tty, "/")
	tty = strings.Map(func(r rune) rune {
		switch {
		case r == '.', r >= '0' && r <= '9', r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
			return r
		}
		return '_'
	}, tty)
	if tty != "" {
		pidS += "-" + tty
	}
	return pidS, true
}

// TabFile is the file name for a tab id (see TabKey).
func TabFile(id string) (string, bool) {
	key, ok := TabKey(id)
	if !ok {
		return "", false
	}
	return tabPrefix + key + tabSuffix, true
}

// tabPID is the shell pid of a tab file name (ok false for other files).
func tabPID(name string) (int, bool) {
	rest, ok := strings.CutPrefix(name, tabPrefix)
	if !ok || !strings.HasSuffix(rest, tabSuffix) {
		return 0, false
	}
	rest = strings.TrimSuffix(rest, tabSuffix)
	pidS, _, _ := strings.Cut(rest, "-")
	pid, err := strconv.Atoi(pidS)
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

// EnsureDir creates dir (mode 0700) or makes an existing one 0700. A
// symlink is refused: the files must stay where we put them.
func EnsureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	return os.Chmod(dir, 0o700)
}

// WriteAtomic writes data to dir/name with mode 0600 through a temp file and
// a rename, so a reader sees the old or the new content, never a part.
func WriteAtomic(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, tmpPrefix+"*") // mode 0600
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	ok = true
	return nil
}

// Write records env as tab id's file in dir and returns its path. It first
// deletes the files of tabs whose shell is gone. An invalid id is an error.
func Write(dir, id string, env []string) (string, error) {
	name, ok := TabFile(id)
	if !ok {
		return "", errors.New("invalid tab id")
	}
	if err := EnsureDir(dir); err != nil {
		return "", err
	}
	Prune(dir)
	if err := WriteAtomic(dir, name, Render(env)); err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// Prune deletes the tab files whose shell process is gone, and temp files
// left by a writer that died.
func Prune(dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		name := e.Name()
		if strings.HasPrefix(name, tmpPrefix) {
			if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > tmpMaxAge {
				_ = os.Remove(filepath.Join(dir, name))
			}
			continue
		}
		if pid, ok := tabPID(name); ok && !alive(pid) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// Activate makes tab (a path Write returned) the environment of the turn
// about to run: current.sh becomes an atomic copy of it. The caller holds
// the conversation's lock, so current.sh belongs to its turn until the next
// turn starts.
func Activate(dir, tab string) error {
	b, err := os.ReadFile(tab)
	if err != nil {
		return err
	}
	return WriteAtomic(dir, CurrentName, b)
}

// ActivateNeutral makes current.sh the neutral file (see Neutral), for a turn
// whose tab could not be recorded. Atomic like Activate.
func ActivateNeutral(dir string) error {
	if err := EnsureDir(dir); err != nil {
		return err
	}
	return WriteAtomic(dir, CurrentName, Neutral())
}

// HookCommand is the shell command of the hook: bin's `hook bash-env` with
// the current.sh path, both quoted.
func HookCommand(bin, current string) string {
	return Quote(bin) + " hook bash-env " + Quote(current)
}

// Prefix is what the hook puts before each Bash command: unset the given
// variables (see Unsets), then source current silently (a broken line in it
// must not stop the command). `builtin` (not `command`, which under zsh looks
// for an external program) keeps a failing unset (a readonly
// variable) from ending a POSIX shell.
func Prefix(current string, unsets []string) string {
	p := ". " + Quote(current) + " >/dev/null 2>&1; "
	if len(unsets) > 0 {
		p = "builtin unset -v " + strings.Join(unsets, " ") + " 2>/dev/null; " + p
	}
	return p
}

// settingsJSON is the --settings file: only the Bash PreToolUse hook.
func settingsJSON(hookCmd string) []byte {
	type hook struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	type matcher struct {
		Matcher string `json:"matcher"`
		Hooks   []hook `json:"hooks"`
	}
	v := struct {
		Hooks struct {
			PreToolUse []matcher `json:"PreToolUse"`
		} `json:"hooks"`
	}{}
	v.Hooks.PreToolUse = []matcher{{Matcher: "Bash", Hooks: []hook{{Type: "command", Command: hookCmd}}}}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return b.Bytes()
}

// WriteSettings writes dir's Claude Code settings file (the hook running
// bin) unless it already holds exactly that, and returns its path.
func WriteSettings(dir, bin string) (string, error) {
	if err := EnsureDir(dir); err != nil {
		return "", err
	}
	path := filepath.Join(dir, SettingsName)
	want := settingsJSON(HookCommand(bin, Current(dir)))
	if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm() == 0o600 {
		if b, err := os.ReadFile(path); err == nil && bytes.Equal(b, want) {
			return path, nil
		}
	}
	if err := WriteAtomic(dir, SettingsName, want); err != nil {
		return "", err
	}
	return path, nil
}
