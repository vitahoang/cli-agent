//go:build linux || darwin || freebsd || netbsd || openbsd

package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/vitahoang/cli-agent/internal/daemon"
	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// `cli-agent turn-dir --tab ID` (hidden, unix only, like attach) prints the
// folder of the tab's background turn (turnfile.TabDir under the runtime dir,
// the daemon socket's folder). It creates nothing. The plugin calls it once,
// lazily: success also tells it the binary has `attach`, a failure (an old
// binary, Windows: the command is unknown there) keeps the foreground path.
func registerTurnDir(r *Root) {
	r.Register(Command{Name: "turn-dir", Hidden: true, Summary: "internal: print a tab's background turn folder (turn-dir --tab ID)", Run: runTurnDir})
}

func runTurnDir(env Env, args []string) int {
	fs := flag.NewFlagSet("turn-dir", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	tab := fs.String("tab", "", "tab id: <shell pid>:<tty>")
	if err := fs.Parse(args); err != nil || *tab == "" || fs.NArg() != 0 {
		fmt.Fprintln(env.Stderr, "usage: cli-agent turn-dir --tab ID")
		return exitUsage
	}
	rt := filepath.Dir(daemon.SocketPath(env.Getenv, runtime.GOOS))
	dir, ok := turnfile.TabDir(rt, *tab)
	if !ok {
		fmt.Fprintln(env.Stderr, "cli-agent: invalid tab id")
		return exitUsage
	}
	fmt.Fprintln(env.Stdout, dir)
	if askKnowsParent(env) {
		fmt.Fprintln(env.Stdout, "parent")
	}
	return 0
}

// askKnowsParent: does this binary's ask take --parent and --tty (T2)? The
// plugin passes them only then (a second output line, "parent"), so it works
// with a build that has attach but not yet those flags, and needs no change
// once they exist. Asked of the real parser: nothing to keep in sync.
func askKnowsParent(env Env) bool {
	e := env
	e.Stderr = io.Discard
	_, ok := parseAsk(e, []string{"--turn-dir", os.TempDir(), "--parent", "1", "--tty", "/dev/null", "--", "m"})
	return ok
}
