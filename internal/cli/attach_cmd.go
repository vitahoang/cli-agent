//go:build linux || darwin || freebsd || netbsd || openbsd

package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/vitahoang/cli-agent/internal/render"
	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// `cli-agent attach` (hidden, unix only; ADR 0006) shows a background turn:
// it replays <turn dir>/out from the saved "seen" offset, follows it until
// the turn ends, and reads the terminal raw meanwhile.
//
//	cli-agent attach --turn-dir D [--pid PID] [--key BYTES] [--semantic] [--color on|off]
//
//	--turn-dir D   the turn folder (required)
//	--pid PID      the pid of the ask the plugin just started ($!). Attach
//	               then ignores a status.json (and an out) of any other
//	               turn, such as a stale one, as "not started yet", until
//	               the turn writes its own. After a 2 s grace a dead PID
//	               ends attach with 1. Without it, whatever status is in
//	               the folder is taken as the turn's
//	--key BYTES    the toggle key's raw bytes, as the terminal sends them
//	               (default NUL, ^@, which cannot be passed in argv, so the
//	               default is what you get by leaving the flag out); may be
//	               several bytes, such as an escape sequence
//	--semantic     wrap what is printed in OSC 133 C ... D;<status>
//	--color on|off dim the "earlier output dropped" line (default off)
//
// Exit codes (the plugin relies on them):
//
//	10   the user pressed the toggle key: attach set detached=true in
//	     status.json (unless the turn had already ended: then it is an end,
//	     see N), saved "seen" and left; the turn runs on
//	N    the turn ended with exit code N: the rest was printed, "seen"
//	     saved. The folder is NOT deleted: the plugin does that
//	1    attach could not run (bad folder, no terminal), or the turn
//	     vanished (no status of its own after a grace period, or its pid
//	     dead, or recycled, before "ended")
//	2    usage error
//	128+N  attach was ended by signal N (TERM, HUP, INT, QUIT): "seen" is
//	     saved and the terminal mode restored. A hangup of the terminal
//	     (EIO, POLLHUP) or a failing stdout counts as SIGHUP: 129, not
//	     detached, "seen" never past what was written
//
// Keys, while attached (the terminal is raw: no echo, no signals):
//
//	the toggle key  detach, as above (OSC 133: D;0 closes the block)
//	Ctrl+C          SIGINT to the turn's pid (again for each press)
//	anything else   discarded, Ctrl+Z too: like today's ask, which ignores
//	                job control, attach cannot be stopped from the keyboard
//
// What the plugin must do: save the tty mode (stty -g) before attach and
// restore it after, because attach cannot restore it when it is killed by
// SIGKILL; pass --pid $!; and keep the toggle key's bytes in sync with
// --key. attach ignores SIGPIPE.
//
// Output is held back when it ends in an unfinished escape sequence or UTF-8
// character, until the rest is there (and "seen" with it), so a detach never
// leaves the terminal in the middle of one.
//
// The recorded pid is trusted only if the process started about when the turn
// did (Linux: /proc; elsewhere a plain kill(pid, 0) check).
const (
	attachExitDetached = 10
	attachExitFailed   = 1
	attachExitHangup   = 128 + int(syscall.SIGHUP)
)

const (
	attachPoll  = 50 * time.Millisecond
	statusFrame = 80 * time.Millisecond // the spinner's pace, as the foreground's tick
	attachGrace = 2 * time.Second
)

type attachOpts struct {
	dir      *turnfile.Dir
	pid      int // the expected turn pid; 0: any status is the turn's
	key      []byte
	semantic bool
	color    bool
	tty      *os.File         // the terminal: input is read from it, mode set on it
	out      io.Writer        // where the turn's output is shown
	status   io.Writer        // where the transient status line is drawn; nil: none
	errOut   io.Writer        // attach's own messages
	signals  <-chan os.Signal // TERM/HUP/INT/QUIT: restore the terminal and leave
	poll     time.Duration
	grace    time.Duration // how long a turn with no status of its own may be silent
}

func registerAttach(r *Root) {
	registerTurnDir(r)
	registerStatusFeed(r)
	r.Register(Command{Name: "attach", Hidden: true, Summary: "internal: show a background turn (attach --turn-dir D)", Run: runAttach})
}

const attachUsage = "usage: cli-agent attach --turn-dir D [--pid PID] [--key BYTES] [--semantic] [--color on|off]"

func runAttach(env Env, args []string) int {
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	var (
		dir      = fs.String("turn-dir", "", "turn folder")
		pid      = fs.Int("pid", 0, "pid of the turn")
		key      = fs.String("key", "", "toggle key bytes (default NUL)")
		semantic = fs.Bool("semantic", false, "wrap output in OSC 133")
		color    = fs.String("color", "off", "on|off")
	)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *dir == "" || fs.NArg() != 0 || *pid < 0 || (*color != "on" && *color != "off") {
		fmt.Fprintln(env.Stderr, attachUsage)
		return exitUsage
	}
	d, err := turnfile.Open(*dir)
	if err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
		return attachExitFailed
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: no terminal: %v\n", err)
		return attachExitFailed
	}
	defer tty.Close()
	k := []byte(*key)
	if len(k) == 0 {
		k = []byte{0}
	}
	signal.Ignore(syscall.SIGPIPE) // a dead stdout is a write error, not a kill
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT)
	defer signal.Stop(sigs)
	o := attachOpts{
		dir: d, pid: *pid, key: k, semantic: *semantic, color: *color == "on",
		tty: tty, out: env.Stdout, errOut: env.Stderr, signals: sigs,
		poll: attachPoll, grace: attachGrace,
	}
	if attachStatusEnabled(o.color, env.Getenv) {
		o.status = env.Stdout
	}
	return attach(o)
}

// attachStatusEnabled: the in-stream status line needs colour, as the
// foreground's does, and CLI_AGENT_NO_STATUS turns it off.
func attachStatusEnabled(color bool, getenv func(string) string) bool {
	return color && getenv != nil && getenv("CLI_AGENT_NO_STATUS") == ""
}

// rawMode switches the terminal to raw input (no line editing, echo or
// signal keys) but keeps output processing, so "\n" still returns the
// carriage. It returns the function that puts the old mode back.
func rawMode(f *os.File) (restore func(), err error) {
	fd := int(f.Fd())
	old, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		return nil, err
	}
	raw := *old
	raw.Iflag &^= unix.ICRNL | unix.INLCR | unix.IGNCR | unix.IXON | unix.ISTRIP
	raw.Lflag &^= unix.ICANON | unix.ECHO | unix.ECHONL | unix.ISIG | unix.IEXTEN
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, ioctlSetTermios, &raw); err != nil {
		return nil, err
	}
	return func() { _ = unix.IoctlSetTermios(fd, ioctlSetTermios, old) }, nil
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// turnAlive: the status's pid is a live process that is the turn, not a
// process that got its pid later.
func turnAlive(st turnfile.Status) bool {
	return pidAlive(st.PID) && pidStartMatches(st.PID, st.Started)
}

// escEnd is the index just after the escape sequence starting at b[i] (an
// ESC), or -1 when b ends inside it.
func escEnd(b []byte, i int) int {
	if i+1 >= len(b) {
		return -1
	}
	switch c := b[i+1]; c {
	case '[': // CSI: parameters, intermediates, a final byte 0x40-0x7e
		for j := i + 2; j < len(b); j++ {
			if b[j] >= 0x40 && b[j] <= 0x7e {
				return j + 1
			}
			if b[j] < 0x20 {
				return j
			}
		}
		return -1
	case ']', 'P', 'X', '^', '_': // strings: end with BEL (OSC) or ST (ESC \)
		for j := i + 2; j < len(b); j++ {
			if b[j] == 7 && c == ']' {
				return j + 1
			}
			if b[j] == 0x1b {
				if j+1 >= len(b) {
					return -1
				}
				if b[j+1] == '\\' {
					return j + 2
				}
				return j
			}
		}
		return -1
	default: // ESC, intermediates, a final byte
		j := i + 1
		for j < len(b) && b[j] >= 0x20 && b[j] <= 0x2f {
			j++
		}
		if j >= len(b) {
			return -1
		}
		return j + 1
	}
}

// incompleteTail is how many bytes at the end of b start an escape sequence
// or a UTF-8 character that is not finished.
func incompleteTail(b []byte) int {
	for i := 0; i < len(b); i++ {
		if b[i] != 0x1b {
			continue
		}
		j := escEnd(b, i)
		if j < 0 {
			return len(b) - i
		}
		i = j - 1
	}
	for n := 1; n <= utf8.UTFMax-1 && n <= len(b); n++ {
		c := b[len(b)-n]
		if c < 0xc0 { // a continuation byte (or ASCII): look further back
			if c < 0x80 {
				return 0
			}
			continue
		}
		if !utf8.FullRune(b[len(b)-n:]) {
			return n
		}
		return 0
	}
	return 0
}

// attach is the whole of the command, with its terminal and sources injected.
func attach(o attachOpts) (rc int) {
	if o.poll <= 0 {
		o.poll = attachPoll
	}
	restore, err := rawMode(o.tty)
	if err != nil {
		fmt.Fprintf(o.errOut, "cli-agent: terminal: %v\n", err)
		return attachExitFailed
	}
	defer restore() // also on a panic

	// Watched: the turn must not notify.
	if st, err := o.dir.Status(); err == nil && st.Detached {
		_ = o.dir.ClearDetached()
	}
	if o.semantic {
		fmt.Fprint(o.out, "\x1b]133;C\a")
	}

	// The transient status line (spec §7.9): drawn at the start of a line
	// only, with the foreground renderer's wording and frames, from the
	// status file; cleared before output, before the block closes and before
	// leaving. It goes to o.status, never to out, so it is not part of seen.
	var (
		drawn     bool
		atBOL     = true // nothing written yet, or the last byte was a newline
		frame     int
		lastText  string
		lastSince time.Time
		lastDraw  time.Time
	)
	clearStatus := func() {
		if drawn {
			_, _ = io.WriteString(o.status, render.ClearStatus)
			drawn = false
		}
	}
	defer clearStatus() // every way out, before the terminal mode goes back
	drawStatus := func(st turnfile.Status, mine bool) {
		if o.status == nil {
			return
		}
		var text string
		ok := true
		switch {
		case !mine || st.PID == 0:
			text, ok = render.StatusWording(false, "")
		case st.State == turnfile.Ended:
			ok = false
		default:
			text, ok = render.StatusWording(st.State == turnfile.Waiting, st.Step)
		}
		if !ok || !atBOL {
			clearStatus()
			return
		}
		now := time.Now()
		if text != lastText {
			lastText, lastSince = text, now
		} else if drawn && now.Sub(lastDraw) < statusFrame {
			return
		}
		_, _ = io.WriteString(o.status, render.StatusLine(frame, text, int(now.Sub(lastSince)/time.Second)))
		frame++
		drawn, lastDraw = true, now
	}
	closeBlock := func(status int) {
		clearStatus()
		if o.semantic {
			fmt.Fprintf(o.out, "\x1b]133;D;%d\a", status)
		}
	}

	seen, turnID := o.dir.Seen()
	canShow := true // out belongs to the turn (see --pid)
	var wantID int64
	// show prints what the turn has written since seen. Unless final, an
	// unfinished escape sequence or character at the end waits for its rest.
	// On a write error seen only covers what was written.
	show := func(final bool) error {
		if !canShow {
			return nil
		}
		c, err := o.dir.ReadOut(seen, turnID, o.color)
		if err != nil || (wantID != 0 && c.TurnID != wantID) {
			return nil
		}
		hold := 0
		if !final {
			hold = incompleteTail(c.Data)
		}
		data := c.Data[:len(c.Data)-hold]
		if len(data) > 0 {
			clearStatus()
			atBOL = data[len(data)-1] == '\n'
			n, err := o.out.Write(data)
			if err != nil {
				notice := 0
				if c.Dropped {
					notice = len(turnfile.DropNotice) + 1
					if o.color {
						notice += len("\x1b[2m\x1b[0m")
					}
				}
				start := c.Next - int64(len(c.Data)-notice)
				seen, turnID = start+int64(max(0, n-notice)), c.TurnID
				return err
			}
		}
		seen, turnID = c.Next-int64(hold), c.TurnID
		return nil
	}
	hangup := func() int { // the terminal or stdout is gone: stop watching
		_ = o.dir.SaveSeen(seen, turnID)
		return attachExitHangup
	}
	finish := func(code int) int {
		if show(true) != nil {
			return hangup()
		}
		_ = o.dir.SaveSeen(seen, turnID)
		closeBlock(code)
		return code
	}

	start := time.Now()
	var pending []byte
	ttyFd := int(o.tty.Fd())
	for {
		// The status is read before the output, so a turn seen as ended has
		// all its output on disk when we read it.
		st, serr := o.dir.Status()
		mine := serr == nil && (o.pid == 0 || st.PID == o.pid)
		canShow = o.pid == 0 || mine
		if mine && o.pid != 0 {
			wantID = st.ID
		}
		if show(false) != nil {
			return hangup()
		}
		switch {
		case mine && st.State == turnfile.Ended:
			return finish(st.Exit)
		case mine && st.PID > 0 && !turnAlive(st):
			// It may have ended while we were showing: look again.
			if again, err := o.dir.Status(); err == nil && again.State == turnfile.Ended {
				return finish(again.Exit)
			}
			clearStatus()
			fmt.Fprintln(o.errOut, "cli-agent: the turn is gone")
			return finish(attachExitFailed)
		case (!mine || st.PID == 0) && time.Since(start) > o.grace && (o.pid == 0 || !pidAlive(o.pid)):
			clearStatus()
			fmt.Fprintln(o.errOut, "cli-agent: the turn left no status")
			return finish(attachExitFailed)
		}

		drawStatus(st, mine)

		select {
		case sig := <-o.signals:
			_ = o.dir.SaveSeen(seen, turnID)
			return 128 + int(sig.(syscall.Signal))
		default:
		}

		ready, perr := ttyReadable(ttyFd, o.poll)
		if perr != nil && !errors.Is(perr, syscall.EINTR) {
			fmt.Fprintf(o.errOut, "cli-agent: terminal: %v\n", perr)
			return attachExitFailed
		}
		if !ready {
			continue
		}
		var buf [256]byte
		m, _ := o.tty.Read(buf[:])
		if m == 0 { // end of file or an error on a readable tty: hung up
			return hangup() // as SIGHUP: the turn's own parent logic takes over
		}
		pending = append(pending, buf[:m]...)
	keys:
		for len(pending) > 0 {
			switch {
			case bytes.HasPrefix(pending, o.key):
				// Detach: one locked update, unless the turn has ended
				// meanwhile, which is an end.
				if show(false) != nil {
					return hangup()
				}
				if o.pid != 0 && !mine { // no status of the turn's own to mark
					_ = o.dir.SaveSeen(seen, turnID)
					closeBlock(0)
					return attachExitDetached
				}
				ended, st, _ := o.dir.TryDetach()
				if ended {
					return finish(st.Exit)
				}
				_ = o.dir.SaveSeen(seen, turnID)
				closeBlock(0)
				return attachExitDetached
			case len(pending) < len(o.key) && bytes.HasPrefix(o.key, pending):
				break keys // the start of the key: wait for the rest
			}
			if pending[0] == 0x03 && mine && turnAlive(st) {
				_ = syscall.Kill(st.PID, syscall.SIGINT)
			}
			pending = pending[1:]
		}
	}
}

// ttyReadable waits up to d for fd to have input. It uses select, not poll:
// macOS poll() does not support devices (man 2 poll, BUGS) and reports a
// terminal as ready at once, so the read after it would block until a key
// and freeze the reply.
func ttyReadable(fd int, d time.Duration) (bool, error) {
	if fd < 0 || fd >= 1024 { // FD_SETSIZE
		return false, fmt.Errorf("fd %d out of range for select", fd)
	}
	var r unix.FdSet
	r.Set(fd)
	tv := unix.NsecToTimeval(d.Nanoseconds())
	n, err := unix.Select(fd+1, &r, nil, nil, &tv)
	if err != nil {
		return false, err
	}
	return n > 0 && r.IsSet(fd), nil
}
