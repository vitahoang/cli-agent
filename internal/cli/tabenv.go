package cli

import (
	"errors"
	"fmt"
	"os"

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

// tabEnvUsed reports whether tg's conversation uses the per-tab environment:
// the main session of Claude Code (the backend with the hook) on a system
// with warm sessions.
func tabEnvUsed(tg *askTarget) bool {
	return tg.conv.main() && tg.name == "claude" && daemonSupported()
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
// shell plugin), else our parent process (the shell that ran us).
func tabID(env Env) string {
	if id := env.Getenv("CLI_AGENT_TAB"); id != "" {
		if _, ok := envtab.TabFile(id); ok {
			return id
		}
	}
	return fmt.Sprintf("%d:", os.Getppid())
}

// activateTabEnv records this tab's environment (our own: the shell's
// exported variables) and makes it current.sh. The caller holds the
// conversation lock, so current.sh belongs to its turn. On failure no stale
// current.sh is left: commands then run with the process's own environment
// rather than another tab's.
func activateTabEnv(env Env) {
	dir := envDir(env)
	tab, err := envtab.Write(dir, tabID(env), os.Environ())
	if err == nil {
		err = envtab.Activate(dir, tab)
	}
	if err != nil {
		if rerr := os.Remove(envtab.Current(dir)); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			err = errors.Join(err, rerr)
		}
		tabEnvWarn(env, err)
	}
}

// tabEnvWarn reports a failure to record the environment. Errors name files,
// never values.
func tabEnvWarn(env Env, err error) {
	fmt.Fprintf(env.Stderr, "cli-agent: tab environment not recorded: %v\n", err)
}
