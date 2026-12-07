//go:build linux || darwin || freebsd || netbsd || openbsd

package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// `cli-agent status-feed --turn-dir D` (hidden, unix only) feeds the shell
// plugin's status line (spec 2026-12-07 §4.2): about every feedInterval it
// prints one line from D/status.json,
//
//	<state> TAB <elapsed seconds> TAB <step> TAB <exit>
//
// state is waiting, running or ended; elapsed counts from "started"; the step
// is the status file's, with tabs and newlines made spaces. It exits after
// printing the ended line (a turn whose process died without writing "ended"
// counts as ended, exit 1), when the folder is gone, or when its reader has
// closed the pipe. Printing starts at once; nothing is printed while the turn
// has not written a status yet.
func registerStatusFeed(r *Root) {
	r.Register(Command{Name: "status-feed", Hidden: true, Summary: "internal: print a background turn's status (status-feed --turn-dir D)", Run: runStatusFeed})
}

// feedInterval is the pause between two lines.
const feedInterval = 200 * time.Millisecond

func runStatusFeed(env Env, args []string) int {
	fs := flag.NewFlagSet("status-feed", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("turn-dir", "", "the turn folder")
	if err := fs.Parse(args); err != nil || *dir == "" || fs.NArg() != 0 {
		fmt.Fprintln(env.Stderr, "usage: cli-agent status-feed --turn-dir D")
		return exitUsage
	}
	statusFeed(env.Stdout, *dir, feedInterval, nil)
	return 0
}

// statusFeed prints the lines until the turn ends, the folder is gone, w
// fails or stop is closed.
func statusFeed(w io.Writer, dir string, every time.Duration, stop <-chan struct{}) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if _, err := os.Stat(dir); err != nil {
			return
		}
		if line, ended, ok := feedLine(dir, time.Now()); ok {
			if _, err := io.WriteString(w, line+"\n"); err != nil || ended {
				return
			}
		}
		select {
		case <-tick.C:
		case <-stop:
			return
		}
	}
}

// feedLine is the line for the status now; ok is false when there is no
// status to report yet.
func feedLine(dir string, now time.Time) (line string, ended, ok bool) {
	st, err := turnfile.ReadStatus(filepath.Join(dir, "status.json"))
	if err != nil {
		return "", false, false
	}
	state, exit := string(st.State), st.Exit
	if st.State != turnfile.Ended && st.PID > 0 && syscall.Kill(st.PID, 0) == syscall.ESRCH {
		state, exit = string(turnfile.Ended), 1
	}
	elapsed := max(now.Unix()-st.Started, 0)
	step := strings.Join(strings.Fields(st.Step), " ")
	return fmt.Sprintf("%s\t%d\t%s\t%d", state, elapsed, step, exit), state == string(turnfile.Ended), true
}
