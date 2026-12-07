// ask through the warm-session daemon (spec §11). The cold path in ask.go is
// the fallback whenever the daemon cannot be used before any output was shown.

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/config"
	"github.com/vitahoang/cli-agent/internal/daemon"
	"github.com/vitahoang/cli-agent/internal/event"
	"github.com/vitahoang/cli-agent/internal/render"
	"github.com/vitahoang/cli-agent/internal/session"
)

const (
	pendingSuffix = ".pending"
	// abandonWait is how long ask keeps waiting for the turn to end after the
	// user's second interrupt before giving up with exit 130.
	abandonWait = 2 * time.Second
	// stopWait bounds how long a version-mismatch restart waits for the old
	// daemon's socket to go away.
	stopWait = 3 * time.Second
)

// acceptTimeout is the liveness timeout for the daemon's accepted frame
// (a variable so tests can shorten it).
var acceptTimeout = daemon.DefaultAcceptTimeout

// pendingKey is the session-store key of the id `warm` chose for a
// conversation that has no stored id yet: ask uses it as a new session and
// promotes it to the stored id once a turn succeeded.
func pendingKey(key string) string { return key + pendingSuffix }

// modelAndMCP maps the config onto Request.Model/NoMCP (claude only).
func modelAndMCP(cfg config.Config, name string) (model string, noMCP bool) {
	if name != "claude" {
		return "", false
	}
	return cfg.Backends.Claude.Model, !cfg.Backends.Claude.MCP
}

// useDaemon reports whether ask should go through the warm-session daemon.
func useDaemon(env Env, be backend.Backend) bool {
	if !daemonSupported() || env.Getenv("CLI_AGENT_NO_DAEMON") != "" {
		return false
	}
	_, ok := be.(backend.Warmer)
	return ok
}

// clientEnv is the environment sent to the daemon (Request.Env): ours,
// without the last command and its status, which are already in the prompt
// and would only leak into the backend's environment.
func clientEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "CLI_AGENT_LAST_CMD=") || strings.HasPrefix(kv, "CLI_AGENT_LAST_EXIT=")
	})
}

// daemonSupported: warm sessions exist on linux and darwin only.
func daemonSupported() bool { return runtime.GOOS == "linux" || runtime.GOOS == "darwin" }

// maxReason bounds the backend stderr tail echoed in the fallback notice.
const maxReason = 500

func socketFor(env Env) string { return daemon.SocketPath(env.Getenv, runtime.GOOS) }

// workDir is the absolute folder the user is in.
func workDir(env Env) (string, error) {
	getwd := env.Getwd
	if getwd == nil {
		getwd = session.Getwd
	}
	cwd, err := getwd()
	if err != nil {
		return "", err
	}
	return filepath.Abs(cwd)
}

type warmAsk struct {
	env       Env
	tg        *askTarget
	req       backend.Request
	stored    string
	pendingID string
	r         *render.Renderer
	out       io.Writer
	status    bool
	color     bool
	sigs      <-chan os.Signal
	note      func(string)
	remember  func(id string) error
	// ts is the background turn's status file (nil in the foreground).
	ts *turnStatus
	cl daemon.Client
	// interrupts counts the interrupt requests seen so far (all attempts).
	// One that arrived before the turn was sent ends ask with 130: the turn
	// is neither sent nor run cold.
	interrupts int
}

// signalled takes an interrupt request queued on w.sigs (for instance one
// that arrived while the daemon was being started) without waiting, and
// reports whether any was ever seen.
func (w *warmAsk) signalled() bool {
	for {
		select {
		case <-w.sigs:
			w.interrupts++
		default:
			return w.interrupts > 0
		}
	}
}

func (w *warmAsk) errf(format string, a ...any) { fmt.Fprintf(w.env.Stderr, format+"\n", a...) }

// fallback prints the one dim notice and tells the caller to run cold.
// A stale warm process for this conversation is dropped first, so it is not
// reused after the cold run diverged from it.
//
// After an interrupt request nothing runs: ask ends with 130.
func (w *warmAsk) fallback(reason string) (int, bool) {
	return w.fallbackDrop(reason, true)
}

// dropWedged bounds the background drop sent to a daemon that did not
// accept the ask (it is unlikely to answer).
const dropWedged = 300 * time.Millisecond

// fallbackDrop is fallback; wait=false sends the drop in the background
// (at most dropWedged) so the cold run starts at once.
func (w *warmAsk) fallbackDrop(reason string, wait bool) (int, bool) {
	w.r.Close()
	if w.signalled() {
		return exitInterrupted, false
	}
	// best effort; an old daemon answers bad_request
	if wait {
		_, _ = w.cl.Drop(context.Background(), w.tg.key)
	} else {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), dropWedged)
			defer cancel()
			_, _ = w.cl.Drop(ctx, w.tg.key)
		}()
	}
	reason = strings.Join(strings.Fields(render.Sanitize(reason)), " ")
	if len(reason) > maxReason {
		reason = strings.ToValidUTF8(reason[:maxReason], "") + "…"
	}
	s := "(warm session unavailable: " + reason + ")"
	if w.color {
		s = ansiDim + s + ansiReset
	}
	fmt.Fprintln(w.env.Stderr, s)
	return 0, true
}

// run performs the turn; fallback=true means nothing was shown and the cold
// path should run instead.
func (w *warmAsk) run() (rc int, fallback bool) {
	cwd, err := w.tg.runDir(w.env)
	if err != nil {
		return w.fallback(err.Error())
	}
	cl := daemon.Client{Socket: socketFor(w.env), AcceptTimeout: acceptTimeout}
	w.cl = cl
	spawn := func() error { return spawnDaemon(w.env) }
	be, key := w.tg.be, w.tg.key

	req := w.req
	if !req.Resume && w.pendingID != "" {
		req.SessionID = w.pendingID
	}
	versionRetried, restarted, inUseRetried := false, false, false
	dc := &daemonCheck{self: daemon.SelfBuild(w.env.Version)}
	upgradeWaits := 0
	for attempt := 0; ; attempt++ {
		if !req.Resume && (req.SessionID == "" || attempt > 0) {
			id, err := newUUID()
			if err != nil {
				w.errf("cli-agent: %v", err)
				return exitBackendErr, false
			}
			if be.SessionStyle() == backend.Preset {
				req.SessionID = id
			}
		}
		if w.signalled() {
			return exitInterrupted, false
		}
		if err := daemon.Ensure(context.Background(), cl.Socket, spawn); err != nil {
			return w.fallback(err.Error())
		}
		if w.signalled() {
			return exitInterrupted, false
		}
		if cold, err := checkDaemon(cl, spawn, dc); cold != "" || err != nil {
			if errors.Is(err, errWedged) {
				return w.fallbackDrop(err.Error(), false)
			}
			if err != nil {
				cold = err.Error()
			}
			return w.fallback(cold)
		}
		versionRetried = versionRetried || dc.stopped
		dreq := daemon.Request{Op: daemon.OpAsk, Key: key, Backend: w.tg.name, Mode: req.Mode,
			SessionID: req.SessionID, Resume: req.Resume, Cwd: cwd, Model: req.Model, NoMCP: req.NoMCP, Prompt: req.Prompt, Env: clientEnv(), Settings: req.Settings}
		res := w.turn(cl, dreq)

		switch {
		case res.err != nil && res.abandoned:
			w.settle(req, res)
			return exitInterrupted, false
		case w.interrupts > 0 && !res.sent && !res.streamed:
			// interrupted before the turn reached the backend: stop here
			w.r.Close()
			return exitInterrupted, false
		case res.err != nil && (res.sent || res.streamed):
			// the turn may be running: never send it again
			w.settle(req, res)
			w.crash("connection to the warm session lost")
			return exitBackendErr, false
		case res.err != nil && errors.Is(res.err, daemon.ErrNotAccepted):
			// the daemon is wedged: nothing was started, so run cold
			return w.fallbackDrop("the warm-session daemon did not respond", false)
		case res.err != nil && !res.streamed:
			// connect error, ECONNREFUSED/ENOENT or EOF before any frame: one
			// restart of the daemon, then cold
			if !restarted {
				restarted = true
				if err := restartDaemon(cl, spawn); err == nil {
					attempt--
					continue
				}
			}
			return w.fallback(res.err.Error())
		}
		end := res.end
		if !end.OK {
			reason := end.Reason
			switch {
			case reason == daemon.ReasonVersion && end.V > daemon.Version:
				return w.fallback(fmt.Sprintf("the running daemon is newer (protocol v%d)", end.V))
			case reason == daemon.ReasonVersion && !versionRetried:
				versionRetried = true
				if err := restartDaemon(cl, spawn); err != nil {
					return w.fallback(err.Error())
				}
				attempt-- // the retry is not a new-session attempt
				continue
			case reason == daemon.ReasonUnknownSession && req.Resume && attempt == 0:
				w.note("previous conversation unavailable, starting a new one")
				_ = w.tg.st.Delete(key)
				_ = w.tg.st.Delete(pendingKey(key))
				req.Resume, req.SessionID = false, ""
				continue
			case !req.Resume && !res.shown && !inUseRetried && (res.inUse || alreadyInUse(reason)):
				// the preset id is taken (a turn under it failed earlier) and
				// the backend exited without running anything: new id, once
				inUseRetried = true
				_ = w.tg.st.Delete(pendingKey(key))
				req.SessionID = ""
				continue
			case reason == daemon.ReasonUpgrading && !res.sent && !res.streamed && upgradeWaits < maxUpgradeWaits:
				// the daemon drained for an upgrade and has exited (it held
				// the ask until its processes were gone): start its
				// successor and send the ask again
				upgradeWaits++
				if err := daemon.EnsureWithin(context.Background(), cl.Socket, spawn, daemon.RestartWait); err != nil {
					return w.fallback(err.Error())
				}
				attempt--
				continue
			case strings.HasPrefix(reason, daemon.ReasonKilled):
				w.settle(req, res)
				return exitInterrupted, false
			case strings.HasPrefix(reason, daemon.ReasonModeChangeFailed):
				// the turn was not sent; the user asked for a mode the backend
				// refused, so running cold would not honour it either
				why := strings.TrimPrefix(strings.TrimPrefix(reason, daemon.ReasonModeChangeFailed), ": ")
				w.errf("cli-agent: could not apply mode %q: %s", req.Mode, render.Sanitize(why))
				return exitBackendErr, false
			case res.sent || res.streamed:
				// the turn may have run (tools too): never run it again
				w.settle(req, res)
				w.crash(reason)
				return exitBackendErr, false
			case reason == daemon.ReasonShuttingDown && !restarted:
				restarted = true
				if err := restartDaemon(cl, spawn); err != nil {
					return w.fallback(err.Error())
				}
				attempt--
				continue
			case strings.HasPrefix(reason, daemon.ReasonSpawn), reason == daemon.ReasonForbidden, reason == daemon.ReasonNotWarmable,
				reason == daemon.ReasonShuttingDown, reason == daemon.ReasonVersion, reason == daemon.ReasonInternal,
				reason == daemon.ReasonUpgrading,
				strings.HasPrefix(reason, daemon.ReasonExited),
				strings.HasPrefix(reason, daemon.ReasonBadRequest) && strings.Contains(reason, "i/o timeout"):
				return w.fallback(reason)
			default:
				w.errf("cli-agent: warm session: %s", reason)
				return exitBackendErr, false
			}
		}
		switch res.term {
		case termInUse:
			if !inUseRetried {
				inUseRetried = true
				_ = w.tg.st.Delete(pendingKey(key))
				req.SessionID = ""
				continue
			}
			w.settle(req, res)
			w.crash("session id already in use")
			return exitBackendErr, false
		case termDone:
			id := end.SessionID
			if id == "" {
				id = res.sessionID // the Session event, as ends of killed/exited turns carry none
			}
			if id == "" {
				id = req.SessionID
			}
			if id != "" && (!req.Resume || id != w.stored) {
				if err := w.remember(id); err != nil {
					w.errf("cli-agent: %v", err)
				}
			}
			return exitOK, false
		case termInterrupted:
			w.settle(req, res)
			return exitInterrupted, false
		case termNotLoggedIn:
			w.settle(req, res)
			w.note("run: " + be.LoginHint())
			return exitUnavailable, false
		default:
			w.settle(req, res)
			return exitBackendErr, false
		}
	}
}

// settle records the outcome of a turn that did not succeed (see
// settleSession), if the daemon sent it to the backend at all.
func (w *warmAsk) settle(req backend.Request, res warmResult) {
	if res.sent {
		settleSession(w.tg.st, w.tg.key, req, w.stored, res.sessionID, w.remember)
	}
}

// crash prints a dead warm process like the cold path prints a crash:
// "✗ claude exited with status 3" and the stderr tail underneath.
func (w *warmAsk) crash(reason string) {
	msg := "✗ " + w.tg.name + ": " + reason
	if rest, ok := strings.CutPrefix(reason, daemon.ReasonExited); ok {
		head, tail, _ := strings.Cut(rest, ": ") // " with status 3", "boom"
		if strings.HasPrefix(rest, ": ") {
			head, tail = "", rest[2:]
		}
		msg = "✗ " + w.tg.name + " exited" + head
		if tail = strings.TrimSpace(render.Sanitize(tail)); tail != "" {
			msg += "\n" + tail
		}
	}
	w.r.Close()
	fmt.Fprintln(w.out, msg)
}

const termInterrupted termKind = 100

type warmResult struct {
	end       daemon.End
	err       error
	term      termKind
	sessionID string
	queued    bool   // another turn of the conversation runs first; we wait
	accepted  bool   // the daemon started our turn and reserved its slot
	turn      uint64 // our turn's id (from accepted), for interrupts
	sent      bool   // the daemon is writing the turn to the backend: never send it again
	streamed  bool   // any event arrived: the turn may have had effects, never rerun it
	shown     bool   // text, a tool or a denial was rendered
	inUse     bool   // the backend said the preset id is taken (not rendered)
	abandoned bool   // we stopped waiting after the second interrupt
}

// frames of an ask other than events, as turn receives them
type (
	queuedFrame   struct{}
	acceptedFrame struct{ turn uint64 }
	sentFrame     struct{}
)

// turn sends one ask and renders its events as they arrive. While another
// turn of the conversation runs the daemon answers queued and the ask waits,
// showing the usual connecting status, for as long as it takes. An
// interrupt request before the accepted frame closes the ask connection
// (the daemon drops a queued ask, or interrupts a turn whose client is
// gone; an interrupt op would find no turn of ours yet). After accepted,
// the first interrupt request opens a second connection with an interrupt
// op naming our turn (the ask connection is kept: closing it would also
// stop the stream we still render); the second one repeats it and gives
// the turn abandonWait to end before giving up.
func (w *warmAsk) turn(cl daemon.Client, dreq daemon.Request) warmResult {
	var res warmResult
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var tick <-chan time.Time
	if w.status {
		w.r.Handle(event.Status{Phase: event.Connecting})
		tk := time.NewTicker(statusInterval)
		defer tk.Stop()
		tick = tk.C
	}

	type outcome struct {
		end daemon.End
		err error
	}
	evc := make(chan any) // unbuffered: every frame is handled before Ask returns
	done := make(chan outcome, 1)
	go func() {
		end, err := cl.Ask(ctx, dreq, daemon.AskHandler{
			Queued:   func() { evc <- queuedFrame{} },
			Accepted: func(turn uint64) { evc <- acceptedFrame{turn} },
			Sent:     func() { evc <- sentFrame{} },
			Event:    func(e event.Event) { evc <- e },
		})
		done <- outcome{end, err}
	}()

	interrupts := 0
	var abandon <-chan time.Time
	var abandonTimer *time.Timer
	defer func() {
		if abandonTimer != nil {
			abandonTimer.Stop()
		}
	}()
	sendInterrupt := func() { turn := res.turn; go func() { _, _ = cl.InterruptTurn(dreq.Key, turn) }() }
	for {
		select {
		case now := <-tick:
			w.r.Tick(now)
		case <-w.sigs:
			interrupts++
			w.interrupts++
			if !res.accepted {
				cancel() // closes the ask: the daemon treats it as an interrupt
				continue
			}
			sendInterrupt()
			if interrupts == 2 {
				abandonTimer = time.NewTimer(abandonWait)
				abandon = abandonTimer.C
			}
		case <-abandon:
			res.abandoned = true
			cancel() // closes the ask connection; the daemon interrupts the turn
			abandon = nil
		case f := <-evc:
			switch f := f.(type) {
			case queuedFrame:
				res.queued = true
				w.ts.waiting()
				continue
			case acceptedFrame:
				res.accepted, res.turn = true, f.turn
				w.ts.running()
				continue
			case sentFrame:
				res.sent = true
				continue
			}
			e := f.(event.Event)
			switch e := e.(type) {
			case event.Session:
				res.sessionID = e.ID
			case event.Text, event.Tool, event.Denied:
				res.shown = true
			case event.Done:
				res.term = termDone
			case event.Error:
				if !dreq.Resume && !res.shown && alreadyInUse(e.Msg) {
					res.term, res.inUse = termInUse, true
					continue // not rendered: run retries with a new id
				}
				switch e.Kind {
				case event.ErrNotLoggedIn:
					res.term = termNotLoggedIn
				case event.ErrInterrupted:
					res.term = termInterrupted
				default:
					res.term = termError
				}
			}
			res.streamed = true
			w.r.Handle(e)
		case o := <-done:
			res.end, res.err = o.end, o.err
			if res.err != nil && errors.Is(res.err, context.Canceled) {
				res.abandoned = true
			}
			if interrupts > 0 && res.err == nil && res.end.OK && res.term == termError {
				res.term = termInterrupted
			}
			return res
		}
	}
}

// errWedged: the daemon took the connection but did not answer in time.
var errWedged = errors.New("the warm-session daemon did not respond")

// maxUpgradeWaits bounds how many times one ask follows a daemon that
// drained for an upgrade to its successor.
const maxUpgradeWaits = 3

// daemonCheck is one command's dealings with the running daemon's build.
type daemonCheck struct {
	self     daemon.Build // this binary
	upgraded bool         // upgrade was sent (at most once per command)
	stopped  bool         // stop was sent to a daemon without the upgrade op
}

// checkDaemon compares the running daemon with this build (spec 2026-12-04
// §12.7–9) before a request is sent to it. It returns a reason to run cold
// for a daemon of a newer protocol: it is never replaced. An older daemon
// (an older protocol, or the same one and daemon.NeedsUpgrade) is sent
// upgrade, once: it then drains in place and holds our request until it has
// exited, and the ask follows it to its successor (ReasonUpgrading). A
// daemon without the upgrade op (protocol v2 answers with its version
// error, an early v3 one with bad_request) is stopped instead, once, and a
// new one started (restartDaemon). A daemon already draining is left to it.
// A probe that fails is ignored (the request itself finds out), except one
// the daemon does not answer in time (its control-request deadline, or
// acceptTimeout if shorter): errWedged, so the ask runs cold at once
// instead of also waiting for the daemon's accept timeout.
//
//	daemon says                          → client does
//	no answer in time                    → cold now (errWedged)
//	other probe error                    → send the request; it finds out
//	newer protocol                       → cold, one dim notice; never replaced
//	draining                             → send the request: held, then retried on the successor
//	upgrade already sent by this command → send the request
//	same protocol, not Stale             → send the request
//	older protocol, or Stale             → upgrade (once); then send the request
//	  upgrade refused (v2, early v3)     → stop (once) + start a new daemon
//	  upgrade: version error, newer      → cold, one dim notice
func checkDaemon(cl daemon.Client, spawn func() error, dc *daemonCheck) (cold string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), acceptTimeout)
	pr, err := cl.ProbeContext(ctx)
	cancel()
	if err != nil {
		var ne net.Error
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout() {
			return "", errWedged
		}
		return "", nil
	}
	newer := func(v int) string { return fmt.Sprintf("the running daemon is newer (protocol v%d)", v) }
	switch {
	case pr.Version > daemon.Version:
		return newer(pr.Version), nil
	case pr.Draining, dc.upgraded:
		return "", nil
	case pr.Version == daemon.Version && !pr.Stale(dc.self):
		return "", nil
	}
	dc.upgraded = true
	end, err := cl.Upgrade()
	switch {
	case err != nil, end.OK:
		return "", nil
	case end.Reason == daemon.ReasonVersion && end.V > daemon.Version:
		return newer(end.V), nil
	}
	dc.stopped = true
	return "", restartDaemon(cl, spawn)
}

// restartDaemon stops a daemon that does not know the upgrade op, waits for
// its socket to go away and starts a new one (which waits for the old one's
// lock, released once its warm processes are stopped). Stopping the daemon
// ends every warm process, including turns running in other shells: they
// see a lost connection. Daemons that know the upgrade op are drained
// instead (checkDaemon), which ends nothing.
func restartDaemon(cl daemon.Client, spawn func() error) error {
	_ = cl.Stop()
	deadline := time.Now().Add(stopWait)
	for {
		c, err := daemon.Dial(cl.Socket)
		if err != nil {
			break
		}
		c.Close()
		if time.Now().After(deadline) {
			return errors.New("old daemon did not stop")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return daemon.EnsureWithin(context.Background(), cl.Socket, spawn, daemon.RestartWait)
}
