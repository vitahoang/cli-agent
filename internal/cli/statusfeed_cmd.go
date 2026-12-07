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
//
// --parent PID is the shell the feed belongs to: the feed exits when that
// process is gone, and when a write blocks for more than feedWriteTimeout (a
// reader that no longer reads), so a feed that leaked into an exec'd program
// or a background job does not outlive its use.
func registerStatusFeed(r *Root) {
	r.Register(Command{Name: "status-feed", Hidden: true, Summary: "internal: print a background turn's status (status-feed --turn-dir D)", Run: runStatusFeed})
}

// feedInterval is the pause between two lines.
const feedInterval = 200 * time.Millisecond

// feedWriteTimeout is how long a write may block before the feed gives up.
const feedWriteTimeout = time.Second

// feedOpts: parent is the pid whose death ends the feed (0: none);
// writeTimeout the longest a write may block (0: feedWriteTimeout).
type feedOpts struct {
	parent       int
	writeTimeout time.Duration
}

func runStatusFeed(env Env, args []string) int {
	fs := flag.NewFlagSet("status-feed", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("turn-dir", "", "the turn folder")
	parent := fs.Int("parent", 0, "pid of the shell")
	if err := fs.Parse(args); err != nil || *dir == "" || fs.NArg() != 0 || *parent < 0 {
		fmt.Fprintln(env.Stderr, "usage: cli-agent status-feed --turn-dir D [--parent PID]")
		return exitUsage
	}
	statusFeed(env.Stdout, *dir, feedInterval, nil, feedOpts{parent: *parent})
	return 0
}

// statusFeed prints the lines until the turn ends, the folder is gone, w
// fails or blocks for too long, the parent is gone or stop is closed.
func statusFeed(w io.Writer, dir string, every time.Duration, stop <-chan struct{}, fo feedOpts) {
	if fo.writeTimeout <= 0 {
		fo.writeTimeout = feedWriteTimeout
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if _, err := os.Stat(dir); err != nil {
			return
		}
		if fo.parent > 0 && !pidAlive(fo.parent) {
			return
		}
		if line, ended, ok := feedLine(dir, time.Now()); ok {
			if !writeWithin(w, line+"\n", fo.writeTimeout) || ended {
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

// writeWithin writes s to w; false when the write failed or had not finished
// after d (the write goroutine is left behind: the caller is about to exit).
func writeWithin(w io.Writer, s string, d time.Duration) bool {
	res := make(chan error, 1)
	go func() { _, err := io.WriteString(w, s); res <- err }()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case err := <-res:
		return err == nil
	case <-t.C:
		return false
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
