// ask: sending a message to the backend.
//
// Output split. Conversation output goes to stdout: the reply, backend
// errors, the "previous conversation unavailable" retry notice, the login
// hint and the "<backend> exited with status N" crash message. Local problems
// (usage errors, backend not installed, conversation busy, config or session
// store failures) go to stderr. A caller can therefore capture or page stdout
// as "what the AI said" and still see local failures on the terminal.
//
// Privacy. The message may be read from stdin (--stdin) and the last command
// from the environment (CLI_AGENT_LAST_CMD / CLI_AGENT_LAST_EXIT) so a shell
// integration never puts them in argv, where `ps` shows them.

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
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/config"
	"github.com/vitahoang/cli-agent/internal/event"
	"github.com/vitahoang/cli-agent/internal/herdr"
	"github.com/vitahoang/cli-agent/internal/proc"
	"github.com/vitahoang/cli-agent/internal/render"
	"github.com/vitahoang/cli-agent/internal/session"
	"github.com/vitahoang/cli-agent/internal/termctx"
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
	killGrace      = 2 * time.Second
	waitDelay      = 2 * time.Second // how long a grandchild may hold our pipes after the child exits
	contextTimeout = time.Second     // terminal context capture
	stderrLimit    = 8 << 10
	statusInterval = 80 * time.Millisecond // spinner frame period
	ansiDim        = "\x1b[2m"
	ansiReset      = "\x1b[0m"
)

// askSignals are the signals ask treats as an interrupt request: Ctrl+C,
// termination and terminal hangup.
var askSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

type askOpts struct {
	backend, mode string
	lastCmd       string
	lastExit      int
	hasLastCmd    bool
	msg           string

	// Hidden flags of a background turn (ADR 0006): the turn's output goes
	// to turnDir/out instead of stdout, at a fixed width and colour.
	turnDir string
	width   int
	color   string // "on", "off"; "" is on unless NO_COLOR is set
	// parent is the pid of the tab's shell: the turn stops when it is gone.
	// tty is where the end-of-turn notification is written ("" = nowhere).
	parent int
	tty    string
	// turn is set while runAskToFile runs the turn (never from the command line).
	turn *turnRun
}

const askUsage = `Usage: cli-agent ask [--backend B] [--mode M] [--last-cmd S] [--last-exit N] (--stdin | -- MSG...)
  --stdin   read the whole message from standard input (not visible in ps)
  --last-cmd / --last-exit default to the environment variables
  CLI_AGENT_LAST_CMD / CLI_AGENT_LAST_EXIT (flags win)`

func parseAsk(env Env, args []string) (askOpts, bool) {
	var o askOpts
	var useStdin bool
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.backend, "backend", "", "backend name")
	fs.StringVar(&o.mode, "mode", "", "permission mode")
	fs.StringVar(&o.lastCmd, "last-cmd", "", "last command line (context)")
	fs.IntVar(&o.lastExit, "last-exit", 0, "exit status of the last command")
	fs.BoolVar(&useStdin, "stdin", false, "read the message from stdin")
	// internal: not in askUsage
	fs.StringVar(&o.turnDir, "turn-dir", "", "background turn folder")
	fs.IntVar(&o.width, "width", 0, "terminal width of a background turn")
	fs.StringVar(&o.color, "color", "", "colour of a background turn: on or off")
	fs.IntVar(&o.parent, "parent", 0, "pid whose death stops a background turn")
	fs.StringVar(&o.tty, "tty", "", "terminal to notify when a background turn ends")
	usage := func(format string, a ...any) (askOpts, bool) {
		fmt.Fprintf(env.Stderr, "cli-agent: "+format+"\n%s\n", append(a, askUsage)...)
		return o, false
	}
	if err := fs.Parse(args); err != nil {
		return usage("%v", err)
	}
	hasExit, hasWidth, hasParent := false, false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "last-cmd":
			o.hasLastCmd = true
		case "last-exit":
			hasExit = true
		case "width":
			hasWidth = true
		case "parent":
			hasParent = true
		}
	})
	if msg := checkTurnFlags(&o, hasWidth, hasParent); msg != "" {
		return usage("%s", msg)
	}
	if !o.hasLastCmd {
		if v := env.Getenv("CLI_AGENT_LAST_CMD"); v != "" {
			o.lastCmd, o.hasLastCmd = v, true
		}
	}
	if !hasExit {
		if v := env.Getenv("CLI_AGENT_LAST_EXIT"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return usage("CLI_AGENT_LAST_EXIT must be an integer, got %q", v)
			}
			o.lastExit = n
		}
	}
	if useStdin {
		if fs.NArg() > 0 {
			return usage("--stdin and a positional message are mutually exclusive")
		}
		in := env.Stdin
		if in == nil {
			in = os.Stdin
		}
		b, err := io.ReadAll(in)
		if err != nil {
			return usage("reading the message from stdin: %v", err)
		}
		o.msg = strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	} else {
		o.msg = strings.TrimSpace(strings.Join(fs.Args(), " "))
	}
	if strings.TrimSpace(o.msg) == "" {
		return usage("empty message")
	}
	return o, true
}

// askTarget is what ask and warm share: the resolved config, backend, mode
// and conversation.
type askTarget struct {
	cfg  config.Config
	name string
	be   backend.Backend
	mode string
	bin  string
	st   *session.Store
	key  string
	conv conversation
}

// runDir is the absolute folder the backend runs in: $HOME for the main
// session (spec §12.4), else the shell's folder.
func (tg *askTarget) runDir(env Env) (string, error) {
	if tg.conv.main() {
		home := homeDir(env)
		if home == "" {
			return "", errors.New("cannot find the home folder ($HOME is not set)")
		}
		return filepath.Abs(home)
	}
	return workDir(env)
}

// coldDir is the folder a cold run starts in: $HOME for the main session,
// else the shell's (our own) working folder, as in M1.
func (tg *askTarget) coldDir(env Env) (string, error) {
	if tg.conv.main() {
		return tg.runDir(env)
	}
	return "", nil
}

// resolveTarget loads the config and resolves backend, mode (checking
// dangerous ones against the config) and the folder's conversation key. On
// failure it has printed the error and returns the exit code.
func resolveTarget(env Env, backendFlag, modeFlag string) (*askTarget, int) {
	errf := func(format string, a ...any) { fmt.Fprintf(env.Stderr, format+"\n", a...) }
	cfg, err := loadConfigFor(env)
	if err != nil {
		errf("cli-agent: %v", err)
		return nil, exitBackendErr
	}

	name := backendFlag
	if name == "" {
		name = cfg.DefaultBackend
	}
	be, found := backend.Get(name)
	if !found {
		errf("cli-agent: unknown backend %q", name)
		return nil, exitUsage
	}

	if m, _ := modelAndMCP(cfg, name); strings.HasPrefix(m, "-") {
		errf("cli-agent: invalid model %q in the config (it must not start with \"-\")", m)
		return nil, exitUsage
	}

	mode := modeFlag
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
		return nil, exitUsage
	}
	if picked.Dangerous && !cfg.AllowDangerousModes {
		errf("cli-agent: mode %q is dangerous; set allow_dangerous_modes = true in the config to use it", mode)
		return nil, exitUsage
	}

	bin, ok := findBinary(env, be)
	if !ok {
		errf("✗ %s is not installed — %s", name, be.InstallHint())
		return nil, exitUnavailable
	}

	conv, rc := sessionFor(env, scopeOf(env, cfg), name)
	if conv.st == nil {
		return nil, rc
	}
	return &askTarget{cfg: cfg, name: name, be: be, mode: mode, bin: bin, st: conv.st, key: conv.key, conv: conv}, 0
}

// runAsk runs one ask and tells herdr (when we run in one of its panes) that
// the agent is working until it ends, whatever way it ends.
func runAsk(env Env, args []string) int {
	if dir := peekTurnDir(args); dir != "" && turnSupported {
		return runAskGuarded(env, args, dir)
	}
	return runAskMain(env, args)
}

// runAskMain is runAsk's body. In a background turn (env.turn set by
// runAskGuarded) its output and errors go into the turn folder.
func runAskMain(env Env, args []string) int {
	// A nested ask fails at once, and a bad command line is a usage error:
	// neither may report the pane working (or idle, while the outer turn runs).
	if inTurn(env, "ask") {
		return exitUsage
	}
	o, ok := parseAsk(env, args)
	if !ok {
		return exitUsage
	}
	h := herdr.New(env.Getenv, env.LookPath)
	h.Working()
	defer h.Idle()
	if o.turnDir != "" {
		if env.turn == nil { // runAsk and parseAsk disagree about the flag
			fmt.Fprintln(env.Stderr, "cli-agent: internal error: turn folder not opened")
			return exitUsage
		}
		o.turn = env.turn
		o.turn.color, o.turn.width = turnColor(env, o.color), o.width
	}
	return runAskTurn(env, o)
}

func runAskTurn(env Env, o askOpts) int {
	ignoreStopSignals()
	errf := func(format string, a ...any) { fmt.Fprintf(env.Stderr, format+"\n", a...) }
	ctx := context.Background()

	tg, rc := resolveTarget(env, o.backend, o.mode)
	if tg == nil {
		return rc
	}
	cfg, name, be, mode, bin, st, key := tg.cfg, tg.name, tg.be, tg.mode, tg.bin, tg.st, tg.key
	if o.turn != nil {
		o.turn.notify = cfg.Render.Notify // the config loaded now decides the notification
	}

	prompt := o.msg
	if cfg.Context.Enabled {
		sources := []termctx.Source{
			termctx.TmuxSource{Getenv: env.Getenv, Message: o.msg},
			termctx.LastCommandSource{Cmd: o.lastCmd, Exit: o.lastExit, Has: o.hasLastCmd},
		}
		cctx, cancel := context.WithTimeout(ctx, contextTimeout)
		c := termctx.Build(cctx, sources, termctx.Options{
			Enabled: true, MaxLines: cfg.Context.MaxLines, MaxBytes: cfg.Context.MaxBytes,
		})
		cancel()
		prompt = termctx.Wrap(c, prompt)
	}
	// where the shell is, first (spec §4.1); also when context is off
	if cwd, err := workDir(env); err == nil {
		prompt = termctx.WithLocation(termctx.Location(cwd, tg.conv.main()), prompt)
	}
	coldDir, err := tg.coldDir(env)
	if err != nil {
		errf("cli-agent: %v", err)
		return exitBackendErr
	}

	sigs := env.Signals
	if sigs == nil {
		ch := make(chan os.Signal, 2)
		signal.Notify(ch, askSignals...)
		defer signal.Stop(ch)
		sigs = ch
	}

	tty := env.ForceTTY
	if f, ok := env.Stdout.(*os.File); ok {
		if fi, err := f.Stat(); err == nil {
			tty = fi.Mode()&os.ModeCharDevice != 0
		}
	}
	color := render.ColorEnabled(tty, env.Getenv)
	ropts := render.Options{ColdCacheNote: cfg.Render.ColdCacheNote}
	if o.turn != nil {
		// rendered to a file: the colour and width were fixed at ask time,
		// the output is stored as it will be replayed (cold-cache note
		// included), and the current step goes to the status file instead of
		// a live status line
		tty, color = true, o.turn.color
		ropts.OnStep, ropts.Width = o.turn.status.step, o.turn.width
	}
	out := &ignoreErrWriter{w: env.Stdout}
	// The live status line needs a colour-capable TTY and no opt-out, and
	// never goes into a file.
	status := color && env.Getenv("CLI_AGENT_NO_STATUS") == "" && o.turn == nil
	ropts.Color, ropts.Status, ropts.TTY = color, status, tty
	r := render.New(out, ropts)
	if o.turn != nil {
		o.turn.status.onReset = r.ResetStep
	}
	defer r.Close()
	note := func(s string) {
		if color {
			s = ansiDim + s + ansiReset
		}
		r.Close() // end any partial line first
		fmt.Fprintln(out, s)
	}

	// The conversation lock is held through the whole ask, warm or cold, and
	// taken before the request is built: a turn running in another shell
	// ends (and stores its id) before this one reads the stored id, so it
	// continues that conversation. reset takes the same lock. The daemon's
	// own queue is only a safety net (spec §12.2).
	unlock, rc := lockConversation(env, st, key, r, status, sigs, o.turn.statusOrNil())
	if unlock == nil {
		return rc
	}
	defer unlock()

	// main session: this tab's environment is the one the turn's commands
	// see; set while holding the lock, so it belongs to our turn
	settings := tabEnvSettings(env, tg)
	if settings != "" {
		activateTabEnv(env)
	}

	var stored, pendingID string
	var hasStored bool
	var req backend.Request
	// load reads the conversation's stored (or pending) id into req.
	load := func() error {
		var err error
		if stored, hasStored, err = st.Get(key); err != nil {
			return err
		}
		req = backend.Request{Prompt: prompt, Mode: mode}
		req.Model, req.NoMCP = modelAndMCP(cfg, name)
		req.Settings = settings
		pendingID = ""
		if hasStored {
			// TODO(M3): honour ModeChangeOnResume (start a new session when the
			// backend cannot change mode on resume and the mode differs).
			req.SessionID, req.Resume = stored, true
		} else if be.SessionStyle() == backend.Preset {
			// an id `warm` preset for this conversation (a new session)
			pendingID, _, _ = st.Get(pendingKey(key))
		}
		return nil
	}
	// remember stores id as the conversation's and clears any pending id. It
	// never overwrites an id stored meanwhile by someone not holding the
	// lock (we do): the stored id is still the one loaded, or none.
	remember := func(id string) error {
		// the turn reported this id: index the conversation (nothing changes
		// for one already indexed); failing to is not worth failing the turn
		_ = st.IndexAdd(name, session.Entry{ID: id, Key: key, Started: indexNow(), First: indexFirst(o.msg)})
		if cur, has, err := st.Get(key); err == nil && has && (!hasStored || cur != stored) {
			return nil
		}
		err := st.Put(key, id)
		_ = st.Delete(pendingKey(key))
		return err
	}

	if useDaemon(env, be) {
		if err := load(); err != nil {
			errf("cli-agent: %v", err)
			return exitBackendErr
		}
		wa := &warmAsk{env: env, tg: tg, req: req, stored: stored, pendingID: pendingID,
			r: r, out: out, status: status, color: color, sigs: sigs, note: note, remember: remember,
			ts: o.turn.statusOrNil()}
		if rc, fallback := wa.run(); !fallback {
			return rc
		}
		o.turn.statusOrNil().running() // it may have waited in the daemon's queue
	}

	// read again (the warm attempt may have changed it)
	if err := load(); err != nil {
		errf("cli-agent: %v", err)
		return exitBackendErr
	}

	inUseRetried := false
	for attempt := 0; ; attempt++ {
		if !req.Resume {
			id := pendingID
			if attempt > 0 || id == "" {
				var err error
				if id, err = newUUID(); err != nil {
					errf("cli-agent: %v", err)
					return exitBackendErr
				}
			}
			if be.SessionStyle() == backend.Preset {
				req.SessionID = id
			}
		}
		var res turnResult
		if rn, ok := be.(backend.Runner); ok {
			res = runRunnerTurn(rn, req, r, status, sigs, req.Resume)
		} else {
			inv, err := be.Command(req)
			if err != nil {
				errf("cli-agent: %v", err)
				return exitBackendErr
			}
			// Argv[0] is the bare binary name; run the one found on PATH.
			argv := append([]string{bin}, inv.Argv[1:]...)
			res = runTurn(be, argv, inv.Stdin, coldDir, r, status, sigs, req.Resume)
		}
		if res.startErr != nil {
			errf("cli-agent: %v", res.startErr)
			return exitBackendErr
		}

		// The turn reached the backend. Which id to remember: the one the
		// stream reported (the backend's own truth); only a successful turn
		// may fall back to the id we preset. Every other ending settles a
		// new session's id the same way (settleSession).
		id := res.sessionID
		switch {
		case res.term == termInUse && !inUseRetried:
			// the preset id is taken (a turn under it failed earlier): new id
			inUseRetried = true
			_ = st.Delete(pendingKey(key))
			continue
		case res.interrupted:
			settleSession(st, key, req, stored, id, remember)
			return exitInterrupted
		case res.term == termDone && res.exit == 0:
			if id == "" && !req.Resume && be.SessionStyle() == backend.Preset {
				id = req.SessionID
			}
			if id != "" && (!req.Resume || id != stored) {
				if err := remember(id); err != nil {
					errf("cli-agent: %v", err)
				}
			}
			return exitOK
		case res.term == termUnknownSession && req.Resume && attempt == 0:
			note("previous conversation unavailable, starting a new one")
			_ = st.Delete(key)
			_ = st.Delete(pendingKey(key))
			req.Resume, req.SessionID = false, ""
			continue
		case res.term == termNotLoggedIn:
			settleSession(st, key, req, stored, id, remember)
			note("run: " + be.LoginHint())
			return exitUnavailable
		case res.term == termError:
			settleSession(st, key, req, stored, id, remember)
			return exitBackendErr
		default:
			settleSession(st, key, req, stored, id, remember)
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

// settleSession records the outcome of a turn that reached the backend and
// did not succeed. Claude writes <id>.jsonl once it processed a turn, even
// one ending in an error, and then refuses that id as a new session ("Session
// ID … is already in use"). So: if the stream reported an id (reportedID),
// it becomes the conversation's (later asks resume it); otherwise a new
// session's pending id is forgotten, so the next ask starts with a fresh one.
// A resumed session keeps its stored id unless the backend reported another.
func settleSession(st *session.Store, key string, req backend.Request, stored, reportedID string, remember func(string) error) {
	switch {
	case reportedID != "" && (!req.Resume || reportedID != stored):
		_ = remember(reportedID)
	case reportedID == "" && !req.Resume:
		_ = st.Delete(pendingKey(key))
	}
}

// alreadyInUse reports whether a backend message says the preset session id
// is taken (Claude: "Error: Session ID … is already in use.").
func alreadyInUse(msg string) bool { return strings.Contains(strings.ToLower(msg), "already in use") }

type termKind int

const (
	termNone termKind = iota
	termDone
	termError
	termUnknownSession
	termNotLoggedIn
	// termInUse: a new session's preset id is taken and nothing was shown;
	// the caller retries once with a new id.
	termInUse
)

type turnResult struct {
	term        termKind
	exit        int
	stderr      string
	sessionID   string // from a Session event
	shown       bool   // text, a tool or a denial was rendered
	interrupted bool
	startErr    error
}

// runTurn starts the backend, renders its events and waits for it to end.
// An unknown-session Error on a resumed turn is not rendered (the caller
// retries). Interrupt requests on sigs are forwarded to the child's process
// group, escalating to SIGKILL after killGrace (or at once on a second
// request); the output is still drained.
//
// Stdout goes through an io.Pipe that is closed as soon as Wait returns, and
// cmd.WaitDelay bounds how long a grandchild that inherited our pipes can
// keep us waiting. Once the child has been waited for, its whole process
// group is killed so no stray grandchild outlives the turn.
func runTurn(be backend.Backend, argv []string, stdin, dir string, r *render.Renderer, status bool, sigs <-chan os.Signal, resumed bool) turnResult {
	var res turnResult
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Dir = dir // "" is ours
	cmd.Env = backend.WithInTurn(os.Environ())
	var tail tailBuffer
	cmd.Stderr = &tail
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.WaitDelay = waitDelay
	if err := proc.Start(cmd); err != nil {
		pw.Close()
		res.startErr = err
		return res
	}
	waitc := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		_ = proc.Kill(cmd.Process) // leftovers of the child's process group
		pw.Close()
		waitc <- err
	}()

	// Live status line: show "connecting…" at once and animate it until the
	// stream ends. The ticker only exists when the renderer shows a status.
	var tick <-chan time.Time
	if status {
		r.Handle(event.Status{Phase: event.Connecting})
		tk := time.NewTicker(statusInterval)
		defer tk.Stop()
		tick = tk.C
	}

	events := make(chan event.Event, 16)
	go func() {
		_ = be.Parse(pr, events)
		_, _ = io.Copy(io.Discard, pr)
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
		case now := <-tick:
			r.Tick(now)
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
			if res.note(e, resumed) {
				r.Handle(e)
			}
		}
	}
	waitErr := <-waitc
	var ee *exec.ExitError
	switch {
	case waitErr == nil, errors.Is(waitErr, exec.ErrWaitDelay): // exited 0, pipes abandoned
	case errors.As(waitErr, &ee):
		res.exit = ee.ExitCode()
		if res.exit < 0 { // killed by a signal
			res.exit = 128
		}
	default:
		res.exit = 1
	}
	res.stderr = tail.String()
	if res.term == termNone && res.exit != 0 && !resumed && !res.shown && alreadyInUse(res.stderr) {
		res.term = termInUse
	}
	return res
}

// note records what event e means for the turn's outcome. It reports whether
// e is to be rendered (an unknown-session error on a resumed turn and a
// taken preset id are not: the caller retries).
func (res *turnResult) note(e event.Event, resumed bool) bool {
	switch e := e.(type) {
	case event.Session:
		res.sessionID = e.ID
	case event.Text, event.Tool, event.Denied:
		res.shown = true
	case event.Done:
		res.term = termDone
	case event.Error:
		switch {
		case e.Kind == event.ErrUnknownSession && resumed:
			res.term = termUnknownSession
			return false
		case !resumed && !res.shown && alreadyInUse(e.Msg):
			res.term = termInUse
			return false
		case e.Kind == event.ErrNotLoggedIn:
			res.term = termNotLoggedIn
		default:
			res.term = termError
		}
	}
	return true
}

// runRunnerTurn is the cold path of a backend without a one-shot command:
// it calls Run and renders the events it streams, as runTurn does for a
// process. An interrupt request cancels the run's context.
func runRunnerTurn(rn backend.Runner, req backend.Request, r *render.Renderer, status bool, sigs <-chan os.Signal, resumed bool) turnResult {
	var res turnResult
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := rn.Run(ctx, req)
	if err != nil {
		res.startErr = err
		return res
	}
	var tick <-chan time.Time
	if status {
		r.Handle(event.Status{Phase: event.Connecting})
		tk := time.NewTicker(statusInterval)
		defer tk.Stop()
		tick = tk.C
	}
	for events != nil {
		select {
		case now := <-tick:
			r.Tick(now)
		case <-sigs:
			res.interrupted = true
			cancel()
		case e, ok := <-events:
			if !ok {
				events = nil
				break
			}
			if res.note(e, resumed) {
				r.Handle(e)
			}
		}
	}
	if res.term == termNone && !res.interrupted {
		res.exit = 1 // the stream ended without a result
	}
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

// lockWaitHook, when set (tests), is called when a command starts waiting
// for a conversation lock another process holds.
var lockWaitHook func()

// takeLock takes key's conversation lock. If another process holds it,
// waiting is called and the wait lasts until the lock is free, ctx ends, or
// limit (if > 0) passes (session.ErrBusy).
func takeLock(ctx context.Context, st *session.Store, key string, limit time.Duration, waiting func()) (func(), error) {
	if unlock, err := st.Lock(ctx, key, time.Nanosecond); !errors.Is(err, session.ErrBusy) {
		return unlock, err
	}
	if waiting != nil {
		waiting()
	}
	if lockWaitHook != nil {
		lockWaitHook()
	}
	return st.Lock(ctx, key, limit)
}

// lockConversation takes the conversation lock for an ask. While another
// shell's turn holds it, the live status shows "connecting…", or without
// one a single waitingLine goes to stderr (the wait has no limit unless
// env.LockTimeout says so); an interrupt request ends the wait with exit
// 130 and nothing sent.
func lockConversation(env Env, st *session.Store, key string, r *render.Renderer, status bool, sigs <-chan os.Signal, ts *turnStatus) (unlock func(), rc int) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		unlock func()
		err    error
	}
	waiting := make(chan struct{}, 1)
	done := make(chan result, 1)
	go func() {
		u, err := takeLock(ctx, st, key, env.LockTimeout, func() { waiting <- struct{}{} })
		done <- result{u, err}
	}()
	var tick <-chan time.Time
	for {
		select {
		case <-waiting:
			if ts != nil {
				ts.waiting() // the status file says it; nothing goes to the output
			} else if status {
				r.Handle(event.Status{Phase: event.Connecting})
				tk := time.NewTicker(statusInterval)
				defer tk.Stop()
				tick = tk.C
			} else {
				// no live status (not a TTY, NO_COLOR...): say why nothing happens
				fmt.Fprintln(env.Stderr, waitingLine)
			}
		case now := <-tick:
			r.Tick(now)
		case <-sigs:
			cancel()
			if res := <-done; res.err == nil {
				res.unlock() // got it just now; not wanted any more
			}
			r.Close()
			return nil, exitInterrupted
		case res := <-done:
			if res.err != nil {
				r.Close()
				fmt.Fprintf(env.Stderr, "cli-agent: %v\n", res.err) // ErrBusy: "conversation busy in another shell"
				return nil, exitBackendErr
			}
			ts.running()
			return res.unlock, 0
		}
	}
}
