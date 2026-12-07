package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/vitahoang/cli-agent/internal/envtab"
)

// Per-tab environment (spec §12 item 6a): the main session's one warm
// process serves every tab, so each ask records its tab's environment and,
// holding the conversation lock, makes it current.sh, which the process's
// Bash hook sources before each command. Folder conversations do not use
// it: their process is started with the tab's environment and replaced when
// it changes (ADR 0004), and several of them may run at once, which a single
// current.sh could not serve.

// executable is the binary the hook runs (a variable for tests).
var executable = os.Executable

// activateNeutral writes the neutral current.sh (a variable for tests).
var activateNeutral = envtab.ActivateNeutral

// tabEnvUsed reports whether tg's conversation uses the per-tab environment:
// the main session of Claude Code (the backend with the hook), unless
// session.tab_env is false, on a system
// with warm sessions.
func tabEnvUsed(tg *askTarget) bool {
	return tg.cfg.Session.TabEnv && tg.conv.main() && tg.name == "claude" && daemonSupported()
}

// tabEnvSettings writes (if needed) the settings file holding the hook and
// returns its path; "" when tg does not use the per-tab environment or the
// file cannot be written (then the process gets no hook, and its commands
// run with the environment it started with).
func tabEnvSettings(env Env, tg *askTarget) string {
	if !tabEnvUsed(tg) {
		return ""
	}
	bin, err := executable()
	if err != nil {
		tabEnvWarn(env, err)
		return ""
	}
	p, err := envtab.WriteSettings(envDir(env), bin)
	if err != nil {
		tabEnvWarn(env, err)
		return ""
	}
	return p
}

// tabID is this tab's id: CLI_AGENT_TAB ("<shell pid>:<tty>", set by the
// shell plugin) when it is well formed, else our parent process (the shell
// that ran us). The variable comes from the environment, so it is not
// trusted: see plainTabID.
func tabID(env Env) string {
	if id := env.Getenv("CLI_AGENT_TAB"); plainTabID(id) {
		if _, ok := envtab.TabFile(id); ok {
			return id
		}
	}
	return fmt.Sprintf("%d:", os.Getppid())
}

// maxTabID bounds the id so the tab file's name stays a valid file name.
const maxTabID = 80

// plainTabID reports whether id looks like what the plugin sets: digits, a
// colon, and a tty path made of [A-Za-z0-9._-] elements, none of them "." or
// "..". Anything else (a path trick, a control character, NUL, a very long
// string) is ignored for the parent's id rather than sanitised.
func plainTabID(id string) bool {
	pid, tty, ok := strings.Cut(id, ":")
	if !ok || len(id) > maxTabID || pid == "" {
		return false
	}
	for _, c := range pid {
		if c < '0' || c > '9' {
			return false
		}
	}
	if tty == "" {
		return true
	}
	if tty[0] != '/' {
		return false
	}
	for _, el := range strings.Split(tty[1:], "/") {
		if el == "" || el == "." || el == ".." {
			return false
		}
		for _, c := range el {
			switch {
			case c == '.', c == '_', c == '-', c >= '0' && c <= '9', c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
			default:
				return false
			}
		}
	}
	return true
}

// activateTabEnv records this tab's environment (our own: the shell's
// exported variables) and makes it current.sh. The caller holds the
// conversation lock, so current.sh belongs to its turn. On failure current.sh
// becomes the neutral file (envtab.Neutral): the hook then unsets everything
// but a small baseline, so the commands see neither the previous tab's
// environment nor the leftovers of the tab that started the process. If even
// that cannot be written, current.sh is removed: the hook then leaves
// commands alone.
func activateTabEnv(env Env) {
	dir := envDir(env)
	tab, err := envtab.Write(dir, tabID(env), os.Environ())
	if err == nil {
		err = envtab.Activate(dir, tab)
	}
	if err != nil {
		if nerr := activateNeutral(dir); nerr != nil {
			err = errors.Join(err, nerr)
			if rerr := os.Remove(envtab.Current(dir)); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				err = errors.Join(err, rerr)
			}
		}
		tabEnvWarn(env, err)
	}
}

// tabEnvWarn reports a failure to record the environment. Errors name files,
// never values.
func tabEnvWarn(env Env, err error) {
	fmt.Fprintf(env.Stderr, "cli-agent: tab environment not recorded: %v\n", err)
}
