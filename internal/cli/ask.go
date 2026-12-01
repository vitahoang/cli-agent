package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/cli-agent/cli-agent/internal/backend"
	_ "github.com/cli-agent/cli-agent/internal/backend/claude" // registers itself
	"github.com/cli-agent/cli-agent/internal/config"
	"github.com/cli-agent/cli-agent/internal/event"
	"github.com/cli-agent/cli-agent/internal/proc"
	"github.com/cli-agent/cli-agent/internal/render"
	"github.com/cli-agent/cli-agent/internal/session"
	"github.com/cli-agent/cli-agent/internal/termctx"
)

// Exit codes of ask (spec §7a-10).
const (
	exitOK          = 0
	exitBackendErr  = 1
	exitUsage       = 2
	exitUnavailable = 3 // backend missing or not logged in
	exitInterrupted = 130
)

const (
	killGrace   = 2 * time.Second
	stderrLimit = 8 << 10
	ansiDim     = "\x1b[2m"
	ansiReset   = "\x1b[0m"
)

type askOpts struct {
	backend, mode string
	lastCmd       string
	lastExit      int
	hasLastCmd    bool
	msg           string
}

func parseAsk(env Env, args []string) (askOpts, bool) {
	var o askOpts
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.backend, "backend", "", "backend name")
	fs.StringVar(&o.mode, "mode", "", "permission mode")
	fs.StringVar(&o.lastCmd, "last-cmd", "", "last command line (context)")
	fs.IntVar(&o.lastExit, "last-exit", 0, "exit status of the last command")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: %v\n%s\n", err, askUsage)
		return o, false
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "last-cmd" {
			o.hasLastCmd = true
		}
	})
	o.msg = strings.TrimSpace(strings.Join(fs.Args(), " "))
	if o.msg == "" {
		fmt.Fprintf(env.Stderr, "cli-agent: empty message\n%s\n", askUsage)
		return o, false
	}
	return o, true
}

const askUsage = "Usage: cli-agent ask [--backend B] [--mode M] [--last-cmd S --last-exit N] -- MSG..."

func runAsk(env Env, args []string) int {
	o, ok := parseAsk(env, args)
	if !ok {
		return exitUsage
	}
	errf := func(format string, a ...any) { fmt.Fprintf(env.Stderr, format+"\n", a...) }

	path, err := config.Path(env.Getenv)
	var cfg config.Config
	if err == nil {
		cfg, err = config.Load(path)
	}
	if err != nil {
		errf("cli-agent: %v", err)
		return exitBackendErr
	}

	name := o.backend
	if name == "" {
		name = cfg.DefaultBackend
	}
	be, found := backend.Get(name)
	if !found {
		errf("cli-agent: unknown backend %q", name)
		return exitUsage
	}

	mode := o.mode
	if mode == "" {
		mode = cfg.DefaultMode[name]
	}
	modes := be.Modes()
	if mode == "" {
		mode = modes[0].Name
	}
	var picked *backend.Mode
	names := make([]string, len(modes))
	for i := range modes {
		names[i] = modes[i].Name
		if modes[i].Name == mode {
			picked = &modes[i]
		}
	}
	if picked == nil {
		errf("cli-agent: invalid mode %q for %s (modes: %s)", mode, name, strings.Join(names, ", "))
		return exitUsage
	}
	if picked.Dangerous && !cfg.AllowDangerousModes {
		errf("cli-agent: mode %q is dangerous; set allow_dangerous_modes = true in the config to use it", mode)
		return exitUsage
	}

	lookPath := env.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	bin, err := lookPath(be.Binary())
	if err != nil {
		errf("✗ %s is not installed — %s", name, be.InstallHint())
		return exitUnavailable
	}

	st, key, _, rc := sessionTarget(env, "ask", []string{"--backend", name})
	if st == nil {
		return rc
	}
	timeout := env.LockTimeout
	if timeout == 0 {
		timeout = session.DefaultLockTimeout
	}
	unlock, err := st.Lock(context.Background(), key, timeout)
	if err != nil {
		errf("cli-agent: %v", err) // ErrBusy: "conversation busy in another shell"
		return exitBackendErr
	}
	defer unlock()

	prompt := o.msg
	if cfg.Context.Enabled {
		sources := []termctx.Source{
			termctx.TmuxSource{Getenv: env.Getenv},
			termctx.LastCommandSource{Cmd: o.lastCmd, Exit: o.lastExit, Has: o.hasLastCmd},
		}
		c := termctx.Build(context.Background(), sources, termctx.Options{
			Enabled: true, MaxLines: cfg.Context.MaxLines, MaxBytes: cfg.Context.MaxBytes,
		})
		prompt = termctx.Wrap(c, prompt)
	}

	sigs := env.Signals
	if sigs == nil {
		ch := make(chan os.Signal, 2)
		signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(ch)
		sigs = ch
	}

	tty := false
	if f, ok := env.Stdout.(*os.File); ok {
		if fi, err := f.Stat(); err == nil {
			tty = fi.Mode()&os.ModeCharDevice != 0
		}
	}
	color := render.ColorEnabled(tty, env.Getenv)
	out := &ignoreErrWriter{w: env.Stdout}
	r := render.New(out, render.Options{Color: color})
	defer r.Close()
	note := func(s string) {
		if color {
			s = ansiDim + s + ansiReset
		}
		r.Close() // end any partial line first
		fmt.Fprintln(out, s)
	}

	stored, hasStored, err := st.Get(key)
	if err != nil {
		errf("cli-agent: %v", err)
		return exitBackendErr
	}

	req := backend.Request{Prompt: prompt, Mode: mode}
	if hasStored {
		req.SessionID, req.Resume = stored, true
	}
	for attempt := 0; ; attempt++ {
		if !req.Resume {
			id, err := newUUID()
			if err != nil {
				errf("cli-agent: %v", err)
				return exitBackendErr
			}
			if be.SessionStyle() == backend.Preset {
				req.SessionID = id
			}
		}
		inv, err := be.Command(req)
		if err != nil {
			errf("cli-agent: %v", err)
			return exitBackendErr
		}
		// Argv[0] is the bare binary name; run the one found on PATH.
		argv := append([]string{bin}, inv.Argv[1:]...)
		res := runTurn(be, argv, inv.Stdin, r, sigs, req.Resume)

		// Remember the id whenever one is known and the turn is not a failure,
		// or the user interrupted (a follow-up can then resume).
		// A Preset backend uses the id we sent; otherwise the stream reports it.
		known := res.sessionID
		if be.SessionStyle() == backend.Preset {
			known = req.SessionID
		}
		switch {
		case res.startErr != nil:
			errf("cli-agent: %v", res.startErr)
			return exitBackendErr
		case res.interrupted:
			if known != "" && !req.Resume {
				_ = st.Put(key, known)
			}
			return exitInterrupted
		case res.term == termDone && res.exit == 0:
			if known != "" && (!req.Resume || known != stored) {
				if err := st.Put(key, known); err != nil {
					errf("cli-agent: %v", err)
				}
			}
			return exitOK
		case res.term == termUnknownSession && req.Resume && attempt == 0:
			note("previous conversation unavailable, starting a new one")
			_ = st.Delete(key)
			req.Resume, req.SessionID = false, ""
			continue
		case res.term == termNotLoggedIn:
			note("run: " + be.LoginHint())
			return exitUnavailable
		case res.term == termError:
			return exitBackendErr
		default:
			msg := fmt.Sprintf("✗ %s exited with status %d", name, res.exit)
			if tail := strings.TrimSpace(render.Sanitize(res.stderr)); tail != "" {
				msg += "\n" + tail
			}
			r.Close()
			fmt.Fprintln(out, msg)
			return exitBackendErr
		}
	}
}

type termKind int

const (
	termNone termKind = iota
	termDone
	termError
	termUnknownSession
	termNotLoggedIn
)

type turnResult struct {
	term        termKind
	exit        int
	stderr      string
	sessionID   string // from a Session event
	interrupted bool
	startErr    error
}

// runTurn starts the backend, renders its events and waits for it to end.
// An unknown-session Error on a resumed turn is not rendered (the caller
// retries). Interrupt requests on sigs are forwarded to the child's process
// group, escalating to SIGKILL after killGrace; the output is still drained.
func runTurn(be backend.Backend, argv []string, stdin string, r *render.Renderer, sigs <-chan os.Signal, resumed bool) turnResult {
	var res turnResult
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = strings.NewReader(stdin)
	var tail tailBuffer
	cmd.Stderr = &tail
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		res.startErr = err
		return res
	}
	if err := proc.Start(cmd); err != nil {
		res.startErr = err
		return res
	}

	events := make(chan event.Event, 16)
	go func() {
		_ = be.Parse(stdout, events)
		_, _ = io.Copy(io.Discard, stdout)
		close(events)
	}()

	var killTimer *time.Timer
	defer func() {
		if killTimer != nil {
			killTimer.Stop()
		}
	}()
	for events != nil {
		select {
		case <-sigs:
			if !res.interrupted {
				res.interrupted = true
				_ = proc.Interrupt(cmd.Process)
				killTimer = time.AfterFunc(killGrace, func() { _ = proc.Kill(cmd.Process) })
			} else {
				_ = proc.Kill(cmd.Process)
			}
		case e, ok := <-events:
			if !ok {
				events = nil
				break
			}
			switch e := e.(type) {
			case event.Session:
				res.sessionID = e.ID
			case event.Done:
				res.term = termDone
			case event.Error:
				switch {
				case e.Kind == event.ErrUnknownSession && resumed:
					res.term = termUnknownSession
					continue // not rendered
				case e.Kind == event.ErrNotLoggedIn:
					res.term = termNotLoggedIn
				default:
					res.term = termError
				}
			}
			r.Handle(e)
		}
	}
	waitErr := cmd.Wait()
	var ee *exec.ExitError
	switch {
	case waitErr == nil:
	case errors.As(waitErr, &ee):
		res.exit = ee.ExitCode()
		if res.exit < 0 { // killed by a signal
			res.exit = 128
		}
	default:
		res.exit = 1
	}
	res.stderr = tail.String()
	return res
}

// tailBuffer keeps the last stderrLimit bytes written to it.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > stderrLimit {
		t.b = t.b[len(t.b)-stderrLimit:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(bytes.ToValidUTF8(t.b, nil)) }

// ignoreErrWriter drops write errors (EPIPE on a closed pager, ...) so a
// closed stdout is never mistaken for a backend failure.
type ignoreErrWriter struct{ w io.Writer }

func (i *ignoreErrWriter) Write(p []byte) (int, error) {
	_, _ = i.w.Write(p)
	return len(p), nil
}

// newUUID returns a random (version 4) UUID.
func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
