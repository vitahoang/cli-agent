package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/cli-agent/cli-agent/internal/config"
	"github.com/cli-agent/cli-agent/internal/session"
)

// sessionTarget resolves the store, key and folder for a session/reset call.
// On failure it has already printed the error and returns the exit code.
func sessionTarget(env Env, name string, args []string) (st *session.Store, key, folder string, rc int) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	backend := fs.String("backend", "", "backend name")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintf(env.Stderr, "Usage: cli-agent %s [--backend B]\n", name)
		return nil, "", "", 2
	}
	if *backend == "" {
		path, err := config.Path(env.Getenv)
		if err == nil {
			var cfg config.Config
			if cfg, err = config.Load(path); err == nil {
				*backend = cfg.DefaultBackend
			}
		}
		if err != nil {
			fmt.Fprintln(env.Stderr, "cli-agent:", err)
			return nil, "", "", 1
		}
	}
	getwd := env.Getwd
	if getwd == nil {
		getwd = os.Getwd
	}
	cwd, err := getwd()
	if err == nil {
		folder, err = session.Folder(cwd)
	}
	if err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return nil, "", "", 1
	}
	st = session.New(session.DefaultDir(env.Getenv, runtime.GOOS, homeDir(env)))
	return st, session.Key(folder, *backend), folder, 0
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
	if err := st.Delete(key); err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return 1
	}
	fmt.Fprintf(env.Stdout, "✦ new conversation for %s\n", tildeHome(folder, homeDir(env)))
	return 0
}

// tildeHome shows a leading $HOME as "~".
func tildeHome(p, home string) string {
	if home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}
