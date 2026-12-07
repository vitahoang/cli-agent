//go:build unix

package cli

import (
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/vitahoang/cli-agent/internal/config"
	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// A background turn belongs to a tab. When the tab goes away (its shell dies,
// SIGHUP, SIGTERM) nobody can read the reply any more, so the turn stops as
// on Ctrl+C and removes its output (spec §4.5). When it ends while the user
// is elsewhere (status.detached) it tells the terminal (spec §4.3).

const (
	// parentPoll is how often the turn looks for its parent's death.
	parentPoll = time.Second
	// notifyWait bounds a write to the tty: a stalled terminal must not hold
	// the process up.
	notifyWait = 2 * time.Second
	seenName   = "seen"
)

// tabWatch turns "the tab is gone" and Ctrl+C into the interrupt requests
// runAskTurn already understands, on the channel it hands out as env.Signals.
type tabWatch struct {
	gone   atomic.Bool // the tab went away (parent died, SIGHUP, SIGTERM)
	mu     sync.Mutex
	second *time.Timer // the abandon-window interrupt, once the tab is gone
	out    chan os.Signal
	stop   chan struct{}
	done   chan struct{}
}

// startTabWatch watches parent (when > 0), SIGHUP, SIGTERM and SIGINT, plus
// whatever arrives on extra (the tests' channel). Call stop when the turn is over.
//
// SIGINT is a plain interrupt (attach forwards the user's Ctrl+C that way). The
// tab going away is an interrupt, followed by a second one if the turn is
// still running after abandonWait: the same as the user's second Ctrl+C.
func startTabWatch(parent int, extra <-chan os.Signal) *tabWatch {
	w := &tabWatch{out: make(chan os.Signal, 4), stop: make(chan struct{}), done: make(chan struct{})}
	in := make(chan os.Signal, 4)
	signal.Notify(in, askSignals...)
	go func() {
		defer close(w.done)
		defer signal.Stop(in)
		var tick <-chan time.Time
		if parent > 0 {
			tk := time.NewTicker(parentPoll)
			defer tk.Stop()
			tick = tk.C
			if !pidAlive(parent) {
				w.tabGone()
			}
		}
		for {
			select {
			case <-w.stop:
				return
			case <-tick:
				if !pidAlive(parent) {
					w.tabGone()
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
func (w *tabWatch) tabGone() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.gone.Store(true)
	w.interrupt()
	if w.second == nil {
		w.second = time.AfterFunc(abandonWait, w.interrupt)
	}
}

func (w *tabWatch) interrupt() {
	select {
	case w.out <- os.Interrupt:
	default:
	}
}

func (w *tabWatch) close() {
	close(w.stop)
	<-w.done
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.second != nil {
		w.second.Stop()
	}
}

// pidAlive: a process with this pid exists (kill with signal 0; EPERM still
// means it exists).
func pidAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// finishTurn runs after the status has ended. A turn whose tab is gone
// deletes its output; otherwise a turn that was detached when its status
// ended (turnStatus.end reports that) notifies the terminal.
func finishTurn(env Env, d *turnfile.Dir, tabGone, detached bool, rc int, tty string) {
	if tabGone {
		_ = os.Remove(d.OutPath())
		_ = os.Remove(filepath.Join(d.Path(), seenName))
		return
	}
	if tty == "" || !detached {
		return
	}
	mode := config.NotifyAuto
	if cfg, err := loadConfigFor(env); err == nil {
		mode = cfg.Render.Notify
	}
	if !notifyAllowed(mode, env.Getenv) {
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
	case config.NotifyOff:
		return false
	}
	return getenv("GHOSTTY_RESOURCES_DIR") != "" ||
		getenv("KITTY_WINDOW_ID") != "" ||
		getenv("WEZTERM_PANE") != "" ||
		getenv("TERM") == "xterm-kitty" ||
		knownNotifyTerminals[getenv("TERM_PROGRAM")]
}

// writeNotification writes the OSC 9 sequence to tty, which is opened
// write-only and never becomes our controlling terminal. A path that cannot
// be opened, or a terminal that does not take the bytes in notifyWait, is
// skipped: the notification is a courtesy.
func writeNotification(tty, text string) {
	f, err := os.OpenFile(tty, os.O_WRONLY|syscall.O_NOCTTY, 0)
	if err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = f.WriteString("\x1b]9;" + text + "\a")
	}()
	select {
	case <-done:
		_ = f.Close()
	case <-time.After(notifyWait):
		// the writer goroutine owns f; the process is about to exit
	}
}

// peekParent is the --parent pid of args, 0 when absent or not a number
// (parseAsk reports the latter).
func peekParent(args []string) int {
	n, _ := strconv.Atoi(peekFlag(args, "parent"))
	return n
}
