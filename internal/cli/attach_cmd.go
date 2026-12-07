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

	"golang.org/x/sys/unix"

	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// `cli-agent attach` (hidden, unix only; ADR 0006) shows a background turn:
// it replays <turn dir>/out from the saved "seen" offset, follows it until
// the turn ends, and reads the terminal raw meanwhile.
//
//	cli-agent attach --turn-dir D [--key BYTES] [--semantic] [--color on|off]
//
//	--turn-dir D   the turn folder (required)
//	--key BYTES    the toggle key's bytes as typed (default NUL, ^@); may be
//	               several bytes, such as an escape sequence
//	--semantic     wrap what is printed in OSC 133 C ... D;<status>
//	--color on|off dim the "earlier output dropped" line (default off)
//
// Exit codes (the plugin relies on them):
//
//	10   the user pressed the toggle key: attach set detached=true in
//	     status.json, saved "seen" and left; the turn runs on
//	N    the turn ended with exit code N (the rest was printed, "seen" saved,
//	     detached cleared). The folder is NOT deleted: the plugin does that
//	1    attach could not run (bad folder, no terminal), or the turn vanished
//	     (no status after a grace period, or its pid is dead before "ended")
//	2    usage error
//	128+N  attach was killed by signal N (SIGTERM, SIGHUP); the terminal
//	     mode was restored first
//
// Keys, while attached (the terminal is raw: no echo, no signals):
//
//	the toggle key  detach, as above (OSC 133: D;0 closes the block)
//	Ctrl+C          SIGINT to the turn's pid (again for each press)
//	Ctrl+Z          restore the terminal, stop our own process group with
//	                SIGTSTP; raw mode returns when it is continued
//	anything else   discarded
const (
	attachExitDetached = 10
	attachExitFailed   = 1
)

const (
	attachPoll  = 50 * time.Millisecond
	attachGrace = 2 * time.Second
)

type attachOpts struct {
	dir      *turnfile.Dir
	key      []byte
	semantic bool
	color    bool
	tty      *os.File         // the terminal: input is read from it, mode set on it
	out      io.Writer        // where the turn's output is shown
	errOut   io.Writer        // attach's own messages
	signals  <-chan os.Signal // SIGTERM/SIGHUP: restore the terminal and leave
	stop     func()           // Ctrl+Z: stop our process group (returns on continue)
	poll     time.Duration
	grace    time.Duration // how long a turn with no status/pid may be silent
}

func registerAttach(r *Root) {
	r.Register(Command{Name: "attach", Hidden: true, Summary: "internal: show a background turn (attach --turn-dir D)", Run: runAttach})
}

func runAttach(env Env, args []string) int {
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	var (
		dir      = fs.String("turn-dir", "", "turn folder")
		key      = fs.String("key", "", "toggle key bytes (default NUL)")
		semantic = fs.Bool("semantic", false, "wrap output in OSC 133")
		color    = fs.String("color", "off", "on|off")
	)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *dir == "" || fs.NArg() != 0 || (*color != "on" && *color != "off") {
		fmt.Fprintln(env.Stderr, "usage: cli-agent attach --turn-dir D [--key BYTES] [--semantic] [--color on|off]")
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
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	return attach(attachOpts{
		dir: d, key: k, semantic: *semantic, color: *color == "on",
		tty: tty, out: env.Stdout, errOut: env.Stderr, signals: sigs,
		stop: func() { _ = syscall.Kill(0, syscall.SIGTSTP) },
		poll: attachPoll, grace: attachGrace,
	})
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

// attach is the whole of the command, with its terminal and sources injected.
func attach(o attachOpts) (rc int) {
	if o.poll <= 0 {
		o.poll = attachPoll
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(o.errOut, "cli-agent: "+format+"\n", a...)
		return attachExitFailed
	}
	restore, err := rawMode(o.tty)
	if err != nil {
		return fail("terminal: %v", err)
	}
	restored := false
	undo := func() {
		if !restored {
			restored = true
			restore()
		}
	}
	defer undo() // also on a panic

	clearDetached := func() { // watched: the turn must not notify
		if st, err := o.dir.Status(); err == nil && st.Detached {
			_ = o.dir.SetDetached(false)
		}
	}
	clearDetached()
	if o.semantic {
		fmt.Fprint(o.out, "\x1b]133;C\a")
	}
	seen, turnID := o.dir.Seen()
	closeBlock := func(status int) {
		if o.semantic {
			fmt.Fprintf(o.out, "\x1b]133;D;%d\a", status)
		}
	}
	// show prints what the turn has written since seen.
	show := func() {
		c, err := o.dir.ReadOut(seen, turnID, o.color)
		if err != nil {
			return
		}
		if len(c.Data) > 0 {
			o.out.Write(c.Data)
		}
		seen = c.Next
		turnID = c.TurnID
	}
	finish := func(code int) int {
		show()
		_ = o.dir.SaveSeen(seen, turnID)
		closeBlock(code)
		return code
	}

	start := time.Now()
	var pending []byte
	fds := []unix.PollFd{{Fd: int32(o.tty.Fd()), Events: unix.POLLIN}}
	tick := o.poll
	for {
		// The status is read before the output, so a turn seen as ended has
		// all its output on disk when we read it.
		st, serr := o.dir.Status()
		show()
		switch {
		case serr == nil && st.State == turnfile.Ended:
			clearDetached()
			return finish(st.Exit)
		case serr == nil && st.PID > 0 && !pidAlive(st.PID):
			fmt.Fprintln(o.errOut, "cli-agent: the turn is gone")
			clearDetached()
			return finish(attachExitFailed)
		case (serr != nil || st.PID == 0) && time.Since(start) > o.grace:
			fmt.Fprintln(o.errOut, "cli-agent: the turn left no status")
			return finish(attachExitFailed)
		}

		select {
		case sig := <-o.signals:
			_ = o.dir.SaveSeen(seen, turnID)
			undo()
			if s, ok := sig.(syscall.Signal); ok {
				return 128 + int(s)
			}
			return 128 + int(syscall.SIGTERM)
		default:
		}

		n, perr := unix.Poll(fds, int(tick/time.Millisecond))
		if perr != nil && !errors.Is(perr, syscall.EINTR) {
			return fail("terminal: %v", perr)
		}
		if n <= 0 {
			continue
		}
		var buf [256]byte
		m, rerr := o.tty.Read(buf[:])
		if m == 0 && (rerr != nil || fds[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0) {
			// the terminal went away: stop watching, the turn goes on
			_ = o.dir.SetDetached(true)
			_ = o.dir.SaveSeen(seen, turnID)
			return attachExitDetached
		}
		pending = append(pending, buf[:m]...)
		for len(pending) > 0 {
			switch {
			case bytes.HasPrefix(pending, o.key):
				show()
				_ = o.dir.SetDetached(true)
				_ = o.dir.SaveSeen(seen, turnID)
				closeBlock(0)
				return attachExitDetached
			case len(pending) < len(o.key) && bytes.HasPrefix(o.key, pending):
				// the start of the key: wait for the rest
				goto more
			}
			switch pending[0] {
			case 0x03:
				if st.PID > 0 {
					_ = syscall.Kill(st.PID, syscall.SIGINT)
				}
			case 0x1a:
				undo()
				if o.stop != nil {
					o.stop()
				}
				// continued: take the terminal over again
				rr, err := rawMode(o.tty)
				if err != nil {
					return fail("terminal: %v", err)
				}
				restore, restored = rr, false
			}
			pending = pending[1:]
		}
	more:
	}
}
