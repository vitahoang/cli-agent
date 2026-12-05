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

	"github.com/vitahoang/cli-agent/internal/daemon"

	"github.com/vitahoang/cli-agent/internal/session"
)

// sessionTarget resolves the store, key and folder for a session/reset call.
// On failure it has already printed the error and returns the exit code.
func sessionTarget(env Env, name string, args []string) (st *session.Store, key, folder string, rc int) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	backend := fs.String("backend", "", "backend name")
	fromCfg := false
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintf(env.Stderr, "Usage: cli-agent %s [--backend B]\n", name)
		return nil, "", "", 2
	}
	if *backend == "" {
		fromCfg = true
		cfg, err := loadConfigFor(env)
		if err != nil {
			fmt.Fprintln(env.Stderr, "cli-agent:", err)
			return nil, "", "", 1
		}
		*backend = cfg.DefaultBackend
	}
	if err := session.ValidBackend(*backend); err != nil {
		src := "--backend"
		if fromCfg {
			src = "default_backend"
		}
		fmt.Fprintf(env.Stderr, "cli-agent: invalid backend (%s): %v\n", src, err)
		return nil, "", "", 2
	}
	return sessionFor(env, *backend)
}

// sessionFor opens the session store and returns the key of the conversation
// for the current folder and the (already validated) backend name.
func sessionFor(env Env, backendName string) (st *session.Store, key, folder string, rc int) {
	getwd := env.Getwd
	if getwd == nil {
		getwd = session.Getwd
	}
	cwd, err := getwd()
	if err == nil {
		folder, err = session.Folder(cwd, homeDir(env))
	}
	if err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return nil, "", "", 1
	}
	dir := env.SessionDir
	if dir == "" {
		dir = session.DefaultDir(env.Getenv, runtime.GOOS, homeDir(env))
	}
	st = session.New(dir)
	return st, session.Key(folder, backendName), folder, 0
}

func homeDir(env Env) string {
	if h := env.Getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

func runSession(env Env, args []string) int {
	st, key, _, rc := sessionTarget(env, "session", args)
	if st == nil {
		return rc
	}
	id, ok, err := st.Get(key)
	if err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return 1
	}
	if ok {
		fmt.Fprintln(env.Stdout, id)
	}
	return 0
}

func runReset(env Env, args []string) int {
	st, key, folder, rc := sessionTarget(env, "reset", args)
	if st == nil {
		return rc
	}
	// waits for a turn running in another shell: it would otherwise store
	// the old conversation's id again when it ends
	unlock, err := takeLock(context.Background(), st, key, resetLockTimeout, func() {
		fmt.Fprintln(env.Stderr, "cli-agent: waiting for the reply in another shell to finish…")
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
	fmt.Fprintf(env.Stdout, "✦ new conversation for %s\n", tildeHome(folder, homeDir(env)))
	return 0
}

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
