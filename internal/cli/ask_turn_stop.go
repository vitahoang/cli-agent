//go:build unix

package cli

import (
	"errors"
	"os"
	"os/signal"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/vitahoang/cli-agent/internal/config"
)

// A background turn belongs to a tab. When the tab goes away (its shell dies,
// SIGHUP, SIGTERM) nobody can read the reply any more, so the turn stops as
// on Ctrl+C and removes its output (spec §4.5). When it ends while the user
// is elsewhere (status.detached) it tells the terminal (spec §4.3).

const (
	// parentPoll is how often the turn looks for its parent's death.
	parentPoll = time.Second
	// notifyWait bounds opening and writing the tty: a stalled terminal must
	// not hold the process up.
	notifyWait = 2 * time.Second
)

// tabWatch turns "the tab is gone" and Ctrl+C into the interrupt requests
// runAskTurn already understands, on the channel it hands out as env.Signals.
type tabWatch struct {
	gone   atomic.Bool // the tab went away (parent died, SIGHUP, SIGTERM)
	in     chan os.Signal
	out    chan os.Signal
	stop   chan struct{}
	done   chan struct{}
	second *time.Timer // the abandon-window interrupt; set by the watch goroutine
}

// startTabWatch watches parent (when > 0), SIGHUP, SIGTERM and SIGINT, plus
// whatever arrives on extra (the tests' channel). Call close when the turn is
// over.
//
// SIGINT is a plain interrupt (attach forwards the user's Ctrl+C that way). The
// tab going away happens once: one interrupt at once and, if the turn still
// runs after abandonWait, a second: the same as the user's second Ctrl+C.
func startTabWatch(parent int, extra <-chan os.Signal) *tabWatch {
	w := &tabWatch{in: make(chan os.Signal, 4), out: make(chan os.Signal, 4), stop: make(chan struct{}), done: make(chan struct{})}
	in := w.in
	signal.Notify(in, askSignals...)
	go func() {
		defer close(w.done)
		var tick <-chan time.Time
		if parent > 0 {
			tk := time.NewTicker(parentPoll)
			defer tk.Stop()
			tick = tk.C
			if !procExists(parent) {
				w.tabGone()
				tick = nil
			}
		}
		for {
			select {
			case <-w.stop:
				return
			case <-tick:
				if !procExists(parent) {
					w.tabGone()
					tick = nil
				}
			case s := <-in:
				w.signal(s)
			case s := <-extra:
				w.signal(s)
			}
		}
	}()
	return w
}

func (w *tabWatch) signal(s os.Signal) {
	if s == syscall.SIGTERM || s == syscall.SIGHUP {
		w.tabGone()
		return
	}
	w.interrupt()
}

// tabGone interrupts the turn, and again after abandonWait if it still runs.
// Only the first call does anything.
func (w *tabWatch) tabGone() {
	if w.gone.Swap(true) {
		return
	}
	w.interrupt()
	w.second = time.AfterFunc(abandonWait, w.interrupt)
}

func (w *tabWatch) interrupt() {
	select {
	case w.out <- os.Interrupt:
	default:
	}
}

// close ends the watch and stops listening for signals (after it a late
// SIGTERM takes the default action, so the turn's status must have ended).
func (w *tabWatch) close() {
	close(w.stop)
	<-w.done
	signal.Stop(w.in)
	if w.second != nil {
		w.second.Stop()
	}
}

// procExists: a process with this pid exists (kill with signal 0; EPERM still
// means it exists). The attach side has its own, for the platforms it builds on.
func procExists(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// notifyTurn writes the end-of-turn notification when the turn ended
// detached, render.notify allows it (mode "" means the config could not be
// loaded: off) and the tab is still there.
func notifyTurn(getenv func(string) string, mode string, parent, rc int, tty string) {
	if tty == "" || !notifyAllowed(mode, getenv) {
		return
	}
	if parent > 0 && !procExists(parent) { // the tab went away at the last moment
		return
	}
	text := "cli-agent: reply ready"
	if rc != exitOK {
		text = "cli-agent: agent stopped"
	}
	writeNotification(tty, text)
}

// knownNotifyTerminals are the TERM_PROGRAM values of terminals that show an
// OSC 9 notification.
var knownNotifyTerminals = map[string]bool{"ghostty": true, "iTerm.app": true, "WezTerm": true, "vscode": true}

// notifyAllowed applies render.notify. "auto" means a terminal known to show
// OSC 9, recognised from the environment the turn inherited from its shell
// (the same family of terminals as the plugin's OSC 133 check).
func notifyAllowed(mode string, getenv func(string) string) bool {
	switch mode {
	case config.NotifyOn:
		return true
	case config.NotifyAuto:
	default:
		return false
	}
	return getenv("GHOSTTY_RESOURCES_DIR") != "" ||
		getenv("KITTY_WINDOW_ID") != "" ||
		getenv("WEZTERM_PANE") != "" ||
		getenv("TERM") == "xterm-kitty" ||
		knownNotifyTerminals[getenv("TERM_PROGRAM")]
}

// writeNotification writes the OSC 9 sequence to tty. The open (non-blocking,
// so a stuck terminal cannot hold it, and never making the tty our
// controlling one) and the write both happen within notifyWait; a path that
// cannot be opened, or a terminal that does not take the bytes in time, is
// skipped: the notification is a courtesy.
func writeNotification(tty, text string) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		f, err := os.OpenFile(tty, os.O_WRONLY|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return
		}
		defer f.Close()
		_ = f.Fd() // back to blocking mode for the write
		_, _ = f.WriteString("\x1b]9;" + text + "\a")
	}()
	select {
	case <-done:
	case <-time.After(notifyWait): // the goroutine is abandoned; the process is about to exit
	}
}

// peekParent is the --parent pid of args, 0 when absent or not a number
// (parseAsk reports the latter).
func peekParent(args []string) int {
	n, _ := strconv.Atoi(peekFlag(args, "parent"))
	return n
}
