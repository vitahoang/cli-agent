package daemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
	"github.com/vitahoang/cli-agent/internal/proc"
)

// Defaults for Options.
const (
	DefaultIdle             = 10 * time.Minute
	DefaultInterruptTimeout = 2 * time.Second
	DefaultStopGrace        = 2 * time.Second
	DefaultReapEvery        = 30 * time.Second
	DefaultSetModeTimeout   = 5 * time.Second
	// DefaultWriteTimeout bounds one frame write to a client. It is long
	// because a client suspended with Ctrl+Z during an ask stops reading:
	// its socket buffer fills and the frame write blocks. Within 60 s a
	// resumed (fg) client simply continues; after that the daemon gives up
	// on it: the turn is interrupted, the connection closed without an End
	// frame, and the resumed client sees EOF (a daemon failure to it).
	DefaultWriteTimeout = 60 * time.Second
	stderrLimit         = 8 << 10
	waitDelay           = 2 * time.Second
)

// Options configures a Manager (and the Serve loop that runs it). Zero values
// take the defaults.
type Options struct {
	// Idle: a warm process unused this long is stopped; the daemon exits
	// after holding none for this long.
	Idle time.Duration
	// InterruptTimeout: after an interrupt is requested, how long the turn
	// may take to end before the process group is killed and dropped.
	InterruptTimeout time.Duration
	// StopGrace: after closing a process's stdin, how long before SIGKILL.
	StopGrace time.Duration
	// WriteTimeout bounds each frame written to a client.
	WriteTimeout time.Duration
	// SetModeTimeout bounds the wait for the backend to confirm a
	// permission-mode change.
	SetModeTimeout time.Duration
	// Now is the clock used for idleness (injectable for tests).
	Now func() time.Time
	// ReapTick drives the idle reaper; nil means a ticker every DefaultReapEvery.
	ReapTick <-chan time.Time
	// Backends looks up a backend by name (default backend.Get).
	Backends func(name string) (backend.Backend, bool)
	// PeerUID returns the uid of a connection's peer (default: SO_PEERCRED
	// on Linux, getpeereid on macOS). UID is the uid peers must have
	// (default os.Getuid()).
	PeerUID func(net.Conn) (int, error)
	UID     int
}

// Manager owns the warm processes, one per conversation key.
//
// Ownership of a process's pipes: while a turn runs (busy) only that turn's
// Ask reads stdout and writes the turn/mode lines; others may only write an
// interrupt (from a goroutine, never blocking the caller) or close stdin.
// Warm never writes control lines, so a mode change is always verified by
// the Ask that needs it.
type Manager struct {
	o Options

	mu         sync.Mutex
	procs      map[string]*warmProc
	emptySince time.Time
	closed     bool
	live       int // spawned processes not yet waited for

	wg    sync.WaitGroup // background goroutines (waiters, stoppers, watchdogs, writers)
	stopc chan struct{}  // closed by the stop op
	stop1 sync.Once
}

// NewManager returns a Manager with o's defaults filled in.
func NewManager(o Options) *Manager {
	if o.Idle <= 0 {
		o.Idle = DefaultIdle
	}
	if o.InterruptTimeout <= 0 {
		o.InterruptTimeout = DefaultInterruptTimeout
	}
	if o.StopGrace <= 0 {
		o.StopGrace = DefaultStopGrace
	}
	if o.WriteTimeout <= 0 {
		o.WriteTimeout = DefaultWriteTimeout
	}
	if o.SetModeTimeout <= 0 {
		o.SetModeTimeout = DefaultSetModeTimeout
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Backends == nil {
		o.Backends = backend.Get
	}
	if o.PeerUID == nil {
		o.PeerUID = peerUID
		o.UID = os.Getuid()
	}
	return &Manager{o: o, procs: map[string]*warmProc{}, emptySince: o.Now(), stopc: make(chan struct{})}
}

// fingerprint is what a warm process was started with, besides the session
// and the mode. A request with another fingerprint replaces an idle process.
type fingerprint struct {
	backend, cwd, model string
	noMCP               bool
	env                 string // hash of the environment, never the environment
}

// warmProc is one long-lived backend process.
type warmProc struct {
	key, backend string
	w            backend.Warmer
	fp           fingerprint
	env          []string // the environment it was started with (for a respawn)
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	out          *os.File // read end of the child's stdout
	reader       *bufio.Reader
	stderr       *tailBuffer
	exited       chan struct{} // closed once the process was waited for
	exitErr      error         // valid after exited

	wmu      sync.Mutex // serialises stdin writes; never held to close stdin
	seq      atomic.Int64
	stopOnce sync.Once

	// guarded by Manager.mu
	mode, sessionID string // sessionID: the reported id, else spawnID
	spawnID         string // the id the process was started with
	resumed         bool
	turns           int // completed turns: the session exists on disk once > 0
	lastUsed        time.Time
	busy            bool
	turnDone        chan struct{} // closed when the current turn ends
	interrupting    bool
	killed          bool // killed because an interrupt was not honoured
}

func (p *warmProc) write(b []byte) error {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_, err := p.stdin.Write(b)
	return err
}

func (p *warmProc) nextID(prefix string) string {
	return prefix + strconv.FormatInt(p.seq.Add(1), 10)
}

// closeStdin closes the stdin pipe without taking wmu: the pipe is a
// pollable *os.File, so Close wakes a Write blocked on a full pipe (it fails
// with os.ErrClosed) instead of waiting behind it.
func (p *warmProc) closeStdin() { _ = p.stdin.Close() }

func (p *warmProc) hasExited() bool {
	select {
	case <-p.exited:
		return true
	default:
		return false
	}
}

// writeAsync writes b to p's stdin in a goroutine and reports the result on
// the returned channel. A full pipe (backend not reading) therefore never
// blocks the caller; the write ends once the backend reads, dies, or stdin
// is closed.
func (m *Manager) writeAsync(p *warmProc, b []byte) <-chan error {
	c := make(chan error, 1)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		c <- p.write(b)
	}()
	return c
}

// writeFirst is writeAsync for the turn line: it takes p's write lock before
// returning, so a write requested afterwards (an interrupt control) is
// written after the turn line, never before it. A backend reading an
// interrupt before the turn ignores it and then runs the whole turn.
func (m *Manager) writeFirst(p *warmProc, b []byte) <-chan error {
	c := make(chan error, 1)
	p.wmu.Lock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		_, err := p.stdin.Write(b)
		p.wmu.Unlock()
		c <- err
	}()
	return c
}

func badRequest(format string, a ...any) End {
	return End{Reason: ReasonBadRequest + ": " + fmt.Sprintf(format, a...)}
}

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// spawnSpec is a validated warm/ask request.
type spawnSpec struct {
	req Request
	w   backend.Warmer
	env []string
	fp  fingerprint
}

// prepare validates a warm/ask request, finds its backend and settles its
// environment (the request's, else the daemon's own).
func (m *Manager) prepare(req Request) (spawnSpec, *End) {
	fail := func(e End) (spawnSpec, *End) { return spawnSpec{}, &e }
	switch {
	case req.Key == "":
		return fail(badRequest("missing key"))
	case req.Mode == "":
		return fail(badRequest("missing mode"))
	case strings.HasPrefix(req.Mode, "-"):
		return fail(badRequest("mode must not start with '-'"))
	case !filepath.IsAbs(req.Cwd):
		return fail(badRequest("cwd must be absolute"))
	case !uuidRE.MatchString(req.SessionID):
		return fail(badRequest("session_id must be a UUID"))
	case strings.HasPrefix(req.Model, "-"):
		return fail(badRequest("model must not start with '-'"))
	}
	be, ok := m.o.Backends(req.Backend)
	if !ok {
		return fail(badRequest("unknown backend %q", req.Backend))
	}
	w, ok := be.(backend.Warmer)
	if !ok {
		return fail(End{Reason: ReasonNotWarmable})
	}
	env := req.Env
	if len(env) == 0 {
		env = os.Environ()
	}
	req.Env, req.Prompt = nil, "" // the spec outlives the request; keep neither around
	return spawnSpec{req: req, w: w, env: env, fp: fingerprint{backend: req.Backend, cwd: req.Cwd,
		model: req.Model, noMCP: req.NoMCP, env: envHash(env)}}, nil
}

// volatileEnv and volatileEnvPrefixes are the environment variables left out
// of a warm process's fingerprint (spec §11, ADR 0004). They differ between
// otherwise identical invocations: shell bookkeeping ("_", the last command;
// OLDPWD, PWD, SHLVL), per-terminal or per-pane ids (tmux, kitty, WezTerm,
// iTerm2, Terminal.app, Ghostty, X11 window), SSH connection details, the
// terminal size, zsh's line-editor state, and cli-agent's own variables
// (CLI_AGENT_LAST_CMD and friends, already part of the prompt). Were they
// hashed, a process pre-warmed from one shell would be replaced by the ask
// from another, or by the ask right after a command ran. They are still
// passed to a process that is spawned. This is the one place to extend.
var (
	volatileEnv = map[string]bool{
		"_": true, "OLDPWD": true, "PWD": true, "SHLVL": true,
		"TMUX_PANE": true, "WINDOWID": true, "KITTY_WINDOW_ID": true,
		"TERM_SESSION_ID": true, "ITERM_SESSION_ID": true,
		"SSH_CONNECTION": true, "SSH_CLIENT": true, "SSH_TTY": true,
		"COLUMNS": true, "LINES": true,
	}
	volatileEnvPrefixes = []string{"CLI_AGENT_", "ZLE_", "GHOSTTY_", "WEZTERM_"}
)

// volatile reports whether the "K=V" entry kv is left out of the fingerprint.
func volatile(kv string) bool {
	k, _, _ := strings.Cut(kv, "=")
	if volatileEnv[k] {
		return true
	}
	for _, p := range volatileEnvPrefixes {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

// envHash identifies an environment without keeping it (order-insensitive),
// ignoring the volatile variables.
func envHash(env []string) string {
	s := slices.DeleteFunc(slices.Clone(env), volatile)
	slices.Sort(s)
	h := sha256.New()
	for _, kv := range s {
		h.Write([]byte(kv))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// lookPath finds file on env's PATH (the last PATH entry wins, as in
// os/exec). Relative PATH elements are skipped: they would resolve against
// the daemon's directory, not the client's.
func lookPath(file string, env []string) (string, error) {
	if strings.ContainsRune(file, os.PathSeparator) {
		return file, nil
	}
	path := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, file)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s: executable file not found in the client's PATH", file)
}

// ensureLocked returns the process for s.req.Key, spawning it if needed. A
// listed process that has exited is replaced (unless a turn still owns it).
// An idle process bound to another session (s.req.SessionID is neither the
// id it was started with nor the one it reported) or with another
// fingerprint is replaced; a busy one gives ReasonBusy. The mode is not
// part of this: Ask changes it on the live process. m.mu is held.
func (m *Manager) ensureLocked(s spawnSpec) (*warmProc, *End) {
	if m.closed {
		return nil, &End{Reason: ReasonShuttingDown}
	}
	req := s.req
	p := m.procs[req.Key]
	if p != nil {
		differs := req.SessionID != p.sessionID && req.SessionID != p.spawnID || p.fp != s.fp
		switch {
		case p.busy && differs:
			return nil, &End{Reason: ReasonBusy}
		case p.busy:
			return p, nil
		case p.hasExited():
			m.dropAndStopLocked(p, false)
			p = nil
		case differs:
			m.dropAndStopLocked(p, true)
			p = nil
		}
	}
	if p != nil {
		return p, nil
	}
	p, err := m.spawnLocked(s)
	if err != nil {
		var be *badReqErr
		if errors.As(err, &be) {
			e := badRequest("%v", be.err)
			return nil, &e
		}
		return nil, &End{Reason: ReasonSpawn + ": " + err.Error()}
	}
	m.procs[req.Key] = p
	return p, nil
}

type badReqErr struct{ err error }

func (e *badReqErr) Error() string { return e.err.Error() }

// spawnLocked starts the warm process in its own process group, with the
// spec's environment and the binary found on that environment's PATH. It
// does not wait for the backend to initialise. m.mu is held.
func (m *Manager) spawnLocked(s spawnSpec) (*warmProc, error) {
	req := s.req
	inv, err := s.w.WarmCommand(backend.Request{Mode: req.Mode, SessionID: req.SessionID,
		Resume: req.Resume, Model: req.Model, NoMCP: req.NoMCP})
	if err != nil {
		return nil, &badReqErr{err}
	}
	path, err := lookPath(inv.Argv[0], s.env)
	if err != nil {
		return nil, err
	}
	cmd := &exec.Cmd{Path: path, Args: inv.Argv, Env: s.env, Dir: req.Cwd}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// A plain OS pipe (not cmd.StdoutPipe) so Wait never closes it under a
	// reader, and no copying goroutine blocks while nobody reads between turns.
	pr, pw, err := os.Pipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	cmd.Stdout = pw
	tail := &tailBuffer{}
	cmd.Stderr = tail
	cmd.WaitDelay = waitDelay
	if err := proc.Start(cmd); err != nil {
		stdin.Close()
		pr.Close()
		pw.Close()
		return nil, err
	}
	pw.Close()
	now := m.o.Now()
	p := &warmProc{
		key: req.Key, backend: req.Backend, w: s.w, fp: s.fp, env: s.env, cmd: cmd, stdin: stdin,
		out: pr, reader: bufio.NewReader(pr), stderr: tail, exited: make(chan struct{}),
		mode: req.Mode, sessionID: req.SessionID, spawnID: req.SessionID, resumed: req.Resume, lastUsed: now,
	}
	m.live++
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		err := cmd.Wait()
		_ = proc.Kill(cmd.Process) // leftovers of the process group
		p.exitErr = err
		m.mu.Lock()
		defer m.mu.Unlock()
		close(p.exited)
		m.live--
		// an idle process that died (crash, bad --resume, OOM) is forgotten
		// at once; a busy one is handled by its turn
		if !p.busy {
			m.dropAndStopLocked(p, false)
		}
	}()
	return p, nil
}

// dropLocked forgets p (it may still be running) and reports whether it was
// listed. m.mu is held.
func (m *Manager) dropLocked(p *warmProc) bool {
	if m.procs[p.key] != p {
		return false
	}
	delete(m.procs, p.key)
	if len(m.procs) == 0 {
		m.emptySince = m.o.Now()
	}
	return true
}

// dropAndStopLocked drops p and, if it was listed, stops it (listing and
// stopping go together, so a process is stopped once). m.mu is held.
func (m *Manager) dropAndStopLocked(p *warmProc, graceful bool) {
	if m.dropLocked(p) {
		m.stop(p, graceful)
	}
}

// stop ends a dropped process in the background: graceful closes stdin and
// kills the group after StopGrace; otherwise it kills at once. The stdout
// pipe is closed once the process is gone and no turn is reading it. Only
// the first call per process acts.
func (m *Manager) stop(p *warmProc, graceful bool) {
	p.stopOnce.Do(func() { m.stopProc(p, graceful) })
}

func (m *Manager) stopProc(p *warmProc, graceful bool) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if graceful {
			p.closeStdin()
			t := time.NewTimer(m.o.StopGrace)
			select {
			case <-p.exited:
			case <-t.C:
				_ = proc.Kill(p.cmd.Process)
			}
			t.Stop()
		} else {
			_ = proc.Kill(p.cmd.Process)
		}
		<-p.exited
		m.mu.Lock()
		var td chan struct{}
		if p.busy {
			td = p.turnDone
		}
		m.mu.Unlock()
		if td != nil {
			<-td
		}
		p.closeStdin()
		_ = p.out.Close()
	}()
}

// Warm makes sure a process exists for req.Key (spawning or replacing it as
// Ask would) and returns without waiting for the backend to initialise.
//
// Warm never changes the mode of an existing process: a mode change is a
// control request whose answer arrives on the process's stdout, which only
// a turn may read, and an unverified change could leave a turn running in
// the wrong mode. A differing mode is applied (and verified) by the next
// Ask, which carries its mode anyway; status keeps showing the mode in
// force.
func (m *Manager) Warm(req Request) End {
	s, end := m.prepare(req)
	if end != nil {
		return *end
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, end := m.ensureLocked(s)
	if end != nil {
		return *end
	}
	if !p.busy {
		p.lastUsed = m.o.Now()
	}
	return End{OK: true, SessionID: p.sessionID}
}

// Drop stops and forgets key's process if it is idle.
func (m *Manager) Drop(key string) End {
	if key == "" {
		return badRequest("missing key")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.procs[key]
	switch {
	case p == nil:
		return End{OK: true, Reason: ReasonNotRunning}
	case p.busy:
		return End{Reason: ReasonBusy}
	}
	m.dropAndStopLocked(p, true)
	return End{OK: true}
}

// reasonClientGone ends an ask whose client went away before the turn was sent;
// the End carrying it is never delivered.
const reasonClientGone = "client gone"

// Ask runs one turn on req.Key's warm process, calling emit for every event
// as it arrives. If ctx ends (client gone) or emit fails, the turn is
// interrupted and drained; the process stays warm. See End for the result.
//
// Mode: if the process runs in another mode, Ask sends the backend's
// set-mode control and waits (SetModeTimeout) for its confirmation. If the
// backend refuses (Claude refuses bypassPermissions on a process not
// launched with it) or does not answer, the process is killed and a new one
// started with the requested mode as a start-up flag, resuming the session
// (or presetting it again if no turn ran yet); if that fails the ask ends
// with ReasonModeChangeFailed and no turn is sent.
//
// Unknown session: when a process started with Resume reports
// ErrUnknownSession, the error is not forwarded, the process is dropped and
// End{Reason: ReasonUnknownSession} is returned; the client then forgets the
// stored id and retries with a new preset id, like the cold path.
func (m *Manager) Ask(ctx context.Context, req Request, emit func(event.Event) error) End {
	return m.ask(ctx, req, nil, nil, emit)
}

// ask is Ask with two callbacks: accepted, called once the request is valid
// and the process slot is reserved (before any backend start-up or mode
// change), and sent, called right before the turn is written to the
// backend. If either fails, nothing is sent to the backend.
func (m *Manager) ask(ctx context.Context, req Request, accepted, sent func() error, emit func(event.Event) error) End {
	s, end := m.prepare(req)
	if end != nil {
		return *end
	}
	m.mu.Lock()
	p, end := m.ensureLocked(s)
	if end != nil {
		m.mu.Unlock()
		return *end
	}
	if p.busy {
		m.mu.Unlock()
		return End{Reason: ReasonBusy}
	}
	m.beginLocked(p)
	needMode := p.mode != req.Mode
	m.mu.Unlock()
	defer func() {
		if p != nil {
			m.endTurn(p)
		}
	}()
	if accepted != nil {
		if err := accepted(); err != nil {
			return End{Reason: reasonClientGone}
		}
	}
	p.stderr.Reset() // a death reason carries this turn's stderr only
	if needMode {
		var end *End
		if p, end = m.changeMode(p, s); end != nil {
			return *end
		}
	}
	if m.interrupted(ctx, p) {
		// interrupted (or client gone) before the turn was sent
		e := event.Error{Msg: "interrupted", Kind: event.ErrInterrupted}
		if emit(e) != nil {
			return End{Reason: reasonClientGone}
		}
		m.mu.Lock()
		id := p.sessionID
		m.mu.Unlock()
		return End{OK: true, SessionID: id}
	}
	if sent != nil && sent() != nil {
		return End{Reason: reasonClientGone}
	}
	// Last look before the turn is written: a client that closed meanwhile
	// (for instance one that gave up waiting for accepted) gets no turn.
	if ctx.Err() != nil {
		return End{Reason: reasonClientGone}
	}
	return m.runTurn(ctx, p, req.Prompt, emit)
}

func (m *Manager) beginLocked(p *warmProc) {
	p.busy, p.interrupting, p.killed = true, false, false
	p.turnDone = make(chan struct{})
}

// endTurn releases p after a turn. A process that exited meanwhile is
// dropped (the waiter left it alone while it was busy).
func (m *Manager) endTurn(p *warmProc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.busy = false
	p.lastUsed = m.o.Now()
	close(p.turnDone)
	if p.hasExited() {
		m.dropLocked(p)
		m.stop(p, false)
	}
}

func (m *Manager) interrupted(ctx context.Context, p *warmProc) bool {
	if ctx.Err() != nil {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return p.interrupting
}

// changeMode switches busy p to s.req.Mode and returns the process the turn
// runs on: p itself once the backend confirmed the change, else a new busy
// process started in that mode (p is released and killed). On failure p is
// released and (nil, End) returned.
func (m *Manager) changeMode(p *warmProc, s spawnSpec) (*warmProc, *End) {
	mode := s.req.Mode
	id := p.nextID("m")
	b, err := p.w.EncodeSetMode(mode, id)
	if err != nil {
		e := badRequest("%v", err)
		m.endTurn(p)
		return nil, &e
	}
	why, ok := m.setMode(p, b, id)
	m.mu.Lock()
	defer m.mu.Unlock()
	if ok {
		p.mode = mode
		return p, nil
	}
	// Refused or unconfirmed: the old mode may still be in force. Replace
	// the process; the start-up flag enforces the mode.
	resume := p.resumed || p.turns > 0
	sid := p.sessionID
	interrupted := p.interrupting
	p.busy = false
	close(p.turnDone)
	m.dropAndStopLocked(p, false)
	if interrupted {
		// interrupted while we waited (the watchdog may have killed it); the
		// turn was never sent, start nothing
		return nil, &End{Reason: ReasonKilled}
	}
	if m.closed {
		return nil, &End{Reason: ReasonShuttingDown}
	}
	ns := s
	ns.req.SessionID, ns.req.Resume = sid, resume
	np, err := m.spawnLocked(ns)
	if err != nil {
		e := End{Reason: ReasonModeChangeFailed + ": " + why + "; restart failed: " + err.Error()}
		return nil, &e
	}
	m.procs[np.key] = np
	m.beginLocked(np)
	return np, nil
}

// setMode writes the set-mode control b and reads p's stdout until the
// control response for id (other lines are skipped: start-up output,
// responses to earlier requests), at most SetModeTimeout. p is busy, so
// nothing else reads its stdout. It returns whether the backend confirmed
// the change, else why not.
func (m *Manager) setMode(p *warmProc, b []byte, id string) (string, bool) {
	if err := p.out.SetReadDeadline(time.Now().Add(m.o.SetModeTimeout)); err != nil {
		return "cannot time the confirmation: " + err.Error(), false
	}
	defer p.out.SetReadDeadline(time.Time{})
	m.writeAsync(p, b) // a failed write shows up as EOF below
	for {
		l, err := p.reader.ReadBytes('\n')
		if len(l) > 0 {
			if rid, ok, msg, ctl := p.w.ParseControlResponse(l); ctl && rid == id {
				if ok {
					return "", true
				}
				return "backend refused: " + msg, false
			}
		}
		switch {
		case err == nil:
		case errors.Is(err, os.ErrDeadlineExceeded):
			return "backend did not confirm within " + m.o.SetModeTimeout.String(), false
		default:
			return "backend exited", false
		}
	}
}

// runTurn sends the turn and streams its events. The turn is written from a
// goroutine while the output is read, so neither a backend that does not
// read stdin nor one that fills stdout first can block the select on ctx.
func (m *Manager) runTurn(ctx context.Context, p *warmProc, prompt string, emit func(event.Event) error) End {
	wrc := m.writeFirst(p, p.w.EncodeTurn(prompt))
	events := make(chan event.Event, 16)
	errc := make(chan error, 1)
	go func() {
		errc <- p.w.ParseTurn(p.reader, events)
		close(events)
	}()
	var sid string
	var term event.Event
	emitting := true
	done := ctx.Done()
	for events != nil {
		select {
		case err := <-wrc:
			wrc = nil
			if err != nil {
				// EPIPE: the process is gone or going. Make sure its stdout
				// ends; ParseTurn still drains what it printed before dying
				// (e.g. a bad --resume's unknown-session result).
				_ = proc.Kill(p.cmd.Process)
			}
		case <-done:
			done, emitting = nil, false
			m.interruptTurn(p)
		case e, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			switch ev := e.(type) {
			case event.Session:
				sid = ev.ID
			case event.Done:
				term = e
			case event.Error:
				term = e
				if ev.Kind == event.ErrUnknownSession && p.resumed {
					continue // the client retries; not shown
				}
			}
			if emitting {
				if err := emit(e); err != nil {
					emitting = false
					if done != nil {
						done = nil
						m.interruptTurn(p)
					}
				}
			}
		}
	}
	if wrc != nil {
		// The turn ended before its line was fully written: the backend is
		// not reading it. Do not let a half-written line reach a later turn.
		t := time.NewTimer(m.o.InterruptTimeout)
		select {
		case <-wrc:
		case <-t.C:
			m.mu.Lock()
			m.dropLocked(p)
			m.mu.Unlock()
			m.stop(p, false)
			<-wrc
		}
		t.Stop()
	}
	if err := <-errc; err != nil || term == nil {
		return m.died(p)
	}
	if e, ok := term.(event.Error); ok && e.Kind == event.ErrUnknownSession && p.resumed {
		m.mu.Lock()
		m.dropAndStopLocked(p, true)
		m.mu.Unlock()
		return End{Reason: ReasonUnknownSession}
	}
	m.mu.Lock()
	if sid != "" {
		p.sessionID = sid
	}
	p.turns++
	id := p.sessionID
	m.mu.Unlock()
	return End{OK: true, SessionID: id}
}

// died handles a process whose stream ended mid-turn: drop it, collect its
// exit status and stderr tail for the reason.
func (m *Manager) died(p *warmProc) End {
	m.mu.Lock()
	m.dropLocked(p)
	killed := p.killed
	m.mu.Unlock()
	_ = proc.Kill(p.cmd.Process)
	t := time.NewTimer(m.o.StopGrace + waitDelay)
	select {
	case <-p.exited:
	case <-t.C:
	}
	t.Stop()
	m.stop(p, false) // closes the pipes once the turn has returned
	if killed {
		return End{Reason: ReasonKilled}
	}
	reason := ReasonExited
	select {
	case <-p.exited:
		var ee *exec.ExitError
		if errors.As(p.exitErr, &ee) && ee.ExitCode() >= 0 {
			reason += " with status " + strconv.Itoa(ee.ExitCode())
		}
	default:
	}
	if s := strings.TrimSpace(p.stderr.String()); s != "" {
		reason += ": " + s
	}
	return End{Reason: reason}
}

// interruptTurn requests an interrupt once per turn: it first starts the
// watchdog that kills the process group if the turn has not ended within
// InterruptTimeout, then writes the interrupt control from a goroutine (the
// write may be stuck behind a turn line the backend is not reading; the
// watchdog's kill unblocks it). It never blocks the caller.
func (m *Manager) interruptTurn(p *warmProc) {
	m.mu.Lock()
	if !p.busy || p.interrupting {
		m.mu.Unlock()
		return
	}
	p.interrupting = true
	td := p.turnDone
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		t := time.NewTimer(m.o.InterruptTimeout)
		defer t.Stop()
		select {
		case <-td:
		case <-t.C:
			m.mu.Lock()
			if p.turnDone == td && p.busy {
				p.killed = true
				m.dropLocked(p)
			}
			m.mu.Unlock()
			_ = proc.Kill(p.cmd.Process)
		}
	}()
	m.writeAsync(p, p.w.EncodeInterrupt(p.nextID("i")))
}

// Interrupt interrupts the turn running on key, if any.
func (m *Manager) Interrupt(key string) End {
	m.mu.Lock()
	p := m.procs[key]
	busy := p != nil && p.busy
	m.mu.Unlock()
	if !busy {
		return End{OK: true, Reason: ReasonNotRunning}
	}
	m.interruptTurn(p)
	return End{OK: true}
}

// Status lists the warm processes, sorted by key. It never includes a
// process's environment.
func (m *Manager) Status() []ProcInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.o.Now()
	out := make([]ProcInfo, 0, len(m.procs))
	for _, p := range m.procs {
		out = append(out, ProcInfo{Key: p.key, Backend: p.backend, Mode: p.mode, SessionID: p.sessionID,
			IdleSeconds: int(now.Sub(p.lastUsed) / time.Second), Busy: p.busy, PID: p.cmd.Process.Pid})
	}
	slices.SortFunc(out, func(a, b ProcInfo) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// Reap stops processes idle for at least Idle and reports whether the
// daemon should exit (no processes for at least Idle).
func (m *Manager) Reap() (exit bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.o.Now()
	for _, p := range m.procs {
		if !p.busy && now.Sub(p.lastUsed) >= m.o.Idle {
			m.dropAndStopLocked(p, true)
		}
	}
	return len(m.procs) == 0 && now.Sub(m.emptySince) >= m.o.Idle
}

// requestStop asks Serve to shut down (the stop op).
func (m *Manager) requestStop() { m.stop1.Do(func() { close(m.stopc) }) }

// shutdown refuses new processes and stops all current ones (stdin closed,
// group killed after StopGrace).
func (m *Manager) shutdown() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, p := range m.procs {
		m.dropAndStopLocked(p, true)
	}
}

// wait blocks until every background goroutine has finished.
func (m *Manager) wait() { m.wg.Wait() }

// Close stops all processes and waits for them. Only for a Manager used
// without Serve (Serve shuts its manager down itself).
func (m *Manager) Close() {
	m.shutdown()
	m.wait()
}

// running is the number of spawned processes not yet exited.
func (m *Manager) running() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.live
}

// tailBuffer keeps the last stderrLimit bytes written to it since the last
// Reset.
type tailBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > stderrLimit {
		t.b = append(t.b[:0:0], t.b[len(t.b)-stderrLimit:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) Reset() {
	t.mu.Lock()
	t.b = nil
	t.mu.Unlock()
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(bytes.ToValidUTF8(t.b, nil))
}
