package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/config"
	"github.com/vitahoang/cli-agent/internal/daemon"
	"github.com/vitahoang/cli-agent/internal/session"
)

// conversation is the conversation a command works on.
type conversation struct {
	st     *session.Store
	key    string
	scope  string // config.ScopeMain or config.ScopeFolder
	folder string // folder scope: the conversation's folder; main scope: ""
}

// main reports whether this is the backend's main session.
func (c conversation) main() bool { return c.scope == config.ScopeMain }

// sessionTarget resolves the conversation for a session/reset call. On
// failure it has already printed the error and returns the exit code.
func sessionTarget(env Env, name string, args []string) (conversation, int) {
	c, _, _, rc := sessionTargetArgs(env, name, args, 0)
	return c, rc
}

// sessionTargetArgs is sessionTarget for a command that also takes up to
// maxPos positional arguments; it returns them and the backend name.
func sessionTargetArgs(env Env, name string, args []string, maxPos int) (conversation, string, []string, int) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	backendName := fs.String("backend", "", "backend name")
	if err := fs.Parse(args); err != nil || fs.NArg() > maxPos {
		fmt.Fprintf(env.Stderr, "Usage: cli-agent %s [--backend B]%s\n", name, map[bool]string{true: " [N]"}[maxPos > 0])
		return conversation{}, "", nil, 2
	}
	cfg, err := loadConfigFor(env)
	if err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return conversation{}, "", nil, 1
	}
	src := "--backend"
	if *backendName == "" {
		*backendName, src = cfg.DefaultBackend, "default_backend"
	}
	if err := session.ValidBackend(*backendName); err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: invalid backend (%s): %v\n", src, err)
		return conversation{}, "", nil, 2
	}
	c, rc := sessionFor(env, scopeOf(env, cfg), *backendName)
	return c, *backendName, fs.Args(), rc
}

// scopeOf is the conversation scope: env.Scope if set, else the config's.
func scopeOf(env Env, cfg config.Config) string {
	if env.Scope != "" {
		return env.Scope
	}
	return cfg.Session.Scope
}

// sessionFor opens the session store and returns the conversation for the
// (already validated) backend name: its main session, or in folder scope
// the current folder's conversation.
func sessionFor(env Env, scope, backendName string) (conversation, int) {
	dir := env.SessionDir
	if dir == "" {
		dir = session.DefaultDir(env.Getenv, runtime.GOOS, homeDir(env))
	}
	c := conversation{st: session.New(dir), scope: scope}
	if c.main() {
		c.key = session.MainKey(backendName)
		return c, 0
	}
	getwd := env.Getwd
	if getwd == nil {
		getwd = session.Getwd
	}
	cwd, err := getwd()
	if err == nil {
		c.folder, err = session.Folder(cwd, homeDir(env))
	}
	if err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return conversation{}, 1
	}
	c.key = session.Key(c.folder, backendName)
	return c, 0
}

func homeDir(env Env) string {
	if h := env.Getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

// inTurn refuses a command run from inside a backend turn (a tool call of
// the conversation's own backend): the turn holds the conversation lock the
// command would wait for, forever.
func inTurn(env Env, what string) bool {
	if env.Getenv(backend.InTurnEnv) == "" {
		return false
	}
	fmt.Fprintf(env.Stderr, "cli-agent: can't %s from inside a cli-agent turn\n", what)
	return true
}

// runSession prints the conversation's scope, key and stored id.
func runSession(env Env, args []string) int {
	c, rc := sessionTarget(env, "session", args)
	if c.st == nil {
		return rc
	}
	id, ok, err := c.st.Get(c.key)
	if err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return 1
	}
	scope := c.scope
	if !c.main() {
		scope += " " + tildeHome(c.folder, homeDir(env))
	}
	if !ok {
		id = "(none)"
	}
	fmt.Fprintf(env.Stdout, "scope: %s\nkey: %s\nid: %s\n", scope, c.key, id)
	return 0
}

func runReset(env Env, args []string) int {
	if inTurn(env, "reset") {
		return exitUsage
	}
	c, rc := sessionTarget(env, "reset", args)
	if c.st == nil {
		return rc
	}
	st, key := c.st, c.key
	// waits for a turn running in another shell: it would otherwise store
	// the old conversation's id again when it ends
	unlock, err := takeLock(context.Background(), st, key, resetLockTimeout, func() {
		fmt.Fprintln(env.Stderr, waitingLine)
	})
	if err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err) // ErrBusy: "conversation busy in another shell"
		return 1
	}
	defer unlock()
	if err := st.Delete(key); err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return 1
	}
	_ = st.Delete(pendingKey(key)) // a pre-warmed id belongs to the old conversation
	dropWarm(env, key)
	if c.main() {
		fmt.Fprintln(env.Stdout, "✦ new conversation (main session, every shell)")
	} else {
		fmt.Fprintf(env.Stdout, "✦ new conversation for %s\n", tildeHome(c.folder, homeDir(env)))
	}
	return 0
}

// waitingLine is printed when a command without a live status line waits
// for the conversation lock.
const waitingLine = "cli-agent: waiting for the reply in another shell to finish…"

// resetDropWait bounds the drop reset sends to the daemon.
const resetDropWait = 500 * time.Millisecond

// dropWarm asks a running daemon to forget key's warm process (it holds the
// old conversation). Errors are ignored: no daemon means nothing to drop,
// and one is never started for this.
func dropWarm(env Env, key string) {
	if !daemonSupported() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), resetDropWait)
	defer cancel()
	_, _ = daemon.Client{Socket: socketFor(env)}.Drop(ctx, key)
}

// tildeHome shows a leading $HOME as "~". home is resolved (symlinks, Clean)
// first because folders are physical paths.
func tildeHome(p, home string) string {
	if home == "" {
		return p
	}
	if h, err := filepath.EvalSymlinks(home); err == nil {
		home = h
	}
	home = filepath.Clean(home)
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

// resetLockTimeout limits how long reset waits for the conversation lock;
// zero (the default) means no limit (Ctrl+C ends the wait).
var resetLockTimeout time.Duration
