package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/envtab"
	"github.com/vitahoang/cli-agent/internal/event"
)

// Defaults for Options.
const (
	DefaultIdle             = 10 * time.Minute
	DefaultInterruptTimeout = 2 * time.Second
	DefaultReapEvery        = 30 * time.Second
	DefaultSetModeTimeout   = 5 * time.Second
	// DefaultWriteTimeout bounds one frame write to a client. It is long
	// because a client suspended with Ctrl+Z during an ask stops reading:
	// its socket buffer fills and the frame write blocks. Within 60 s a
	// resumed (fg) client simply continues; after that the daemon gives up
	// on it: the turn is interrupted, the connection closed without an End
	// frame, and the resumed client sees EOF (a daemon failure to it).
	DefaultWriteTimeout = 60 * time.Second
	// DefaultDrainTimeout bounds an upgrade's drain (spec 2026-12-04 §12.8).
	DefaultDrainTimeout = 10 * time.Minute
	// sessionsGoneWait bounds how long a stopping daemon waits for its
	// sessions' processes to end before it answers the asks it held and
	// releases its lock. Close kills a process group after its grace period
	// (Claude: 2 s after stdin closed), so this is a backstop. It must stay
	// below lockWait, which a successor spends waiting for the lock.
	sessionsGoneWait = 5 * time.Second
)

// Options configures a Manager (and the Serve loop that runs it). Zero values
// take the defaults.
type Options struct {
	// Idle: a warm session unused this long is stopped; the daemon exits
	// after holding none for this long.
	Idle time.Duration
	// InterruptTimeout: after an interrupt is requested, how long the turn
	// may take to end before it is abandoned (the session dropped; a stdio
	// backend's process group is killed).
	InterruptTimeout time.Duration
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
	// DrainTimeout bounds an upgrade's drain: turns still running then are
	// killed (default DefaultDrainTimeout).
	DrainTimeout time.Duration
	// Build is what status reports about the daemon's binary.
	Build Build
}

// Manager owns the warm sessions, one per conversation key.
//
// Turns of one conversation run one at a time, in arrival order: an ask
// first takes its key's turn (turnQueue), waiting behind the asks before it,
// and only then looks at the session. While an ask holds the turn only it
// calls SetMode and Turn on the session; others may only call Interrupt or
// Close. Warm never changes the mode and leaves a conversation whose turn is
// held alone, so a mode change is always verified by the Ask that needs it.
type Manager struct {
	o Options

	mu         sync.Mutex
	procs      map[string]*warmProc
	queues     map[string]*turnQueue // present while an ask holds the key's turn
	nextTurn   uint64                // last turn id handed out
	emptySince time.Time
	closed     bool
	closedc    chan struct{} // closed by wake, once the sessions ended: wakes queued and held asks
	woken      bool
	live       int // started sessions not yet ended

	// Upgrade (drain in place): draining is set and drainc closed by
	// Upgrade; drainedc is closed once no ask holds a turn any more.
	draining bool
	drainc   chan struct{}
	drainedc chan struct{}
	drained  bool

	// afterTakeTurn (tests) runs right after an ask took its turn.
	afterTakeTurn func()

	wg    sync.WaitGroup // background goroutines (waiters, closers, watchdogs)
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
	if o.DrainTimeout <= 0 {
		o.DrainTimeout = DefaultDrainTimeout
	}
	return &Manager{o: o, procs: map[string]*warmProc{}, queues: map[string]*turnQueue{}, emptySince: o.Now(),
		stopc: make(chan struct{}), closedc: make(chan struct{}), drainc: make(chan struct{}), drainedc: make(chan struct{})}
}

// turnQueue is a conversation's turn: one ask holds it (the queue exists),
// the asks in waiting wait for it in arrival order. Guarded by Manager.mu.
type turnQueue struct {
	waiting []chan struct{} // closed to hand the turn to that ask
}

// takeTurn waits until the ask may run its turn on key (FIFO). An ask that
// has to wait first calls queued (the client then knows it is not wedged).
// It returns an End, and holds nothing, when the client went away (or
// queued failed) or the daemon shuts down meanwhile; otherwise the caller
// holds key's turn and must releaseTurn it.
//
// While the daemon drains for an upgrade no turn starts: an ask arriving
// then, or still waiting in a queue, or handed the turn after the drain
// began, is held (see hold) and never runs here.
func (m *Manager) takeTurn(ctx context.Context, key string, queued func() error) *End {
	m.mu.Lock()
	if m.draining {
		m.mu.Unlock()
		return m.hold(ctx, queued)
	}
	if m.closed {
		m.mu.Unlock()
		return &End{Reason: ReasonShuttingDown}
	}
	q := m.queues[key]
	if q == nil {
		m.queues[key] = &turnQueue{}
		m.mu.Unlock()
		return nil
	}
	w := make(chan struct{})
	q.waiting = append(q.waiting, w)
	m.mu.Unlock()

	var end End
	if queued != nil && queued() != nil {
		end = End{Reason: reasonClientGone}
	} else {
		select {
		case <-w:
			m.mu.Lock()
			if !m.draining {
				m.mu.Unlock()
				return nil
			}
			m.releaseTurnLocked(key) // the drain began: start nothing, pass it on
			m.mu.Unlock()
			return m.hold(ctx, nil)
		case <-m.drainc:
			m.leaveQueue(key, q, w)
			return m.hold(ctx, nil) // queued was sent already
		case <-ctx.Done():
			end = End{Reason: reasonClientGone}
		case <-m.closedc:
			end = End{Reason: ReasonShuttingDown}
		}
	}
	m.leaveQueue(key, q, w)
	return &end
}

// leaveQueue takes the waiter w out of key's queue q, passing the turn on if
// it was handed to w meanwhile.
func (m *Manager) leaveQueue(key string, q *turnQueue, w chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	select {
	case <-w:
		m.releaseTurnLocked(key)
	default:
		q.waiting = slices.DeleteFunc(q.waiting, func(c chan struct{}) bool { return c == w })
	}
}

// hold keeps an ask that may not start its turn (the daemon drains for an
// upgrade) until the old daemon is done: it first calls queued (if not
// nil: the client shows its connecting status and applies no timeout),
// then waits until every session of this daemon has ended (wake), and
// answers ReasonUpgrading: the client then waits for the successor and
// sends the ask again. Holding the ask (instead of telling the client to
// retry at once) means the client never polls the old daemon, and by the
// time it is told to retry, the old daemon's processes are gone and its
// listener closed, so the ask cannot reach the old daemon again and its
// session is not "in use" by an old process. A client that goes away
// meanwhile just leaves.
func (m *Manager) hold(ctx context.Context, queued func() error) *End {
	if queued != nil && queued() != nil {
		return &End{Reason: reasonClientGone}
	}
	select {
	case <-m.closedc:
	case <-ctx.Done():
		select {
		case <-m.closedc: // the connection was closed because the daemon is done
		default:
			return &End{Reason: reasonClientGone}
		}
	}
	return &End{Reason: ReasonUpgrading}
}

// releaseTurn hands key's turn to the next waiting ask, if any.
func (m *Manager) releaseTurn(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releaseTurnLocked(key)
}

func (m *Manager) releaseTurnLocked(key string) {
	q := m.queues[key]
	if len(q.waiting) == 0 {
		delete(m.queues, key)
		m.checkDrainedLocked()
		return
	}
	w := q.waiting[0]
	q.waiting = q.waiting[1:]
	close(w)
}

// waiting is the number of asks queued on key (not counting the running one).
func (m *Manager) waiting(key string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if q := m.queues[key]; q != nil {
		return len(q.waiting)
	}
	return 0
}

// fingerprint is what a warm session was started with, besides the session
// id and the mode. A request with another fingerprint replaces an idle one.
//
// In the main session (settings set) the environment is not part of it:
// the process keeps the environment it started with, and each turn's
// commands take the sending tab's from the hook (spec §12 item 6a).
type fingerprint struct {
	backend, cwd, model string
	noMCP               bool
	settings            string
	env                 string // hash of the environment, never the environment; "" with settings
}

// warmProc is one warm backend session.
type warmProc struct {
	key, backend string
	s            backend.WarmSession
	fp           fingerprint

	closeOnce sync.Once
	closeErr  error // what Close returned

	// guarded by Manager.mu
	mode, sessionID string // sessionID: the reported id, else the session's own
	spawnID         string // the id the session was started with
	resumed         bool
	turns           int // completed turns: the session exists on disk once > 0
	lastUsed        time.Time
	busy            bool
	turn            uint64        // the current (or last) ask's turn id
	turnDone        chan struct{} // closed when the current ask ends
	turnSent        bool          // the current ask's turn was handed to the session
	interrupting    bool
	killed          bool // killed because an interrupt was not honoured
}

func (p *warmProc) hasExited() bool {
	select {
	case <-p.s.Done():
		return true
	default:
		return false
	}
}

func badRequest(format string, a ...any) End {
	return End{Reason: ReasonBadRequest + ": " + fmt.Sprintf(format, a...)}
}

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
	case strings.HasPrefix(req.Model, "-"):
		return fail(badRequest("model must not start with '-'"))
	case req.Settings != "" && !filepath.IsAbs(req.Settings):
		return fail(badRequest("settings must be absolute"))
	}
	be, ok := m.o.Backends(req.Backend)
	if !ok {
		return fail(badRequest("unknown backend %q", req.Backend))
	}
	w, ok := be.(backend.Warmer)
	if !ok {
		return fail(End{Reason: ReasonNotWarmable})
	}
	if !slices.ContainsFunc(be.Modes(), func(md backend.Mode) bool { return md.Name == req.Mode }) {
		return fail(badRequest("%s: unknown mode %q", req.Backend, req.Mode))
	}
	if !be.ValidSessionID(req.SessionID) {
		return fail(badRequest("session_id is not a valid %s session id", req.Backend))
	}
	env := req.Env
	if len(env) == 0 {
		env = os.Environ()
	}
	req.Env, req.Prompt = nil, "" // the spec outlives the request; keep neither around
	fp := fingerprint{backend: req.Backend, cwd: req.Cwd, model: req.Model, noMCP: req.NoMCP, settings: req.Settings}
	if req.Settings == "" {
		fp.env = envHash(env)
	}
	return spawnSpec{req: req, w: w, env: env, fp: fp}, nil
}

// volatile reports whether the "K=V" entry kv is left out of the
// fingerprint: shell bookkeeping, per-terminal ids, the terminal size,
// cli-agent's own variables... (ADR 0004). They are still passed to a
// process that is spawned. The list lives in envtab.Volatile.
func volatile(kv string) bool {
	k, _, _ := strings.Cut(kv, "=")
	return envtab.Volatile(k)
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

// ensureLocked returns the session for s.req.Key, starting it if needed. A
// listed session that has ended is replaced, and so is one bound to another
// conversation (s.req.SessionID is neither the id it was started with nor
// the one it reported) or with another fingerprint. The caller holds the
// key's turn (or, for Warm, checked that nobody does), so the session is
// idle. The mode is not part of this: Ask changes it on the live session.
// m.mu is held.
func (m *Manager) ensureLocked(s spawnSpec) (*warmProc, *End) {
	if m.closed {
		return nil, &End{Reason: ReasonShuttingDown}
	}
	req := s.req
	p := m.procs[req.Key]
	if p != nil {
		differs := req.SessionID != p.sessionID && req.SessionID != p.spawnID || p.fp != s.fp
		switch {
		case p.busy: // cannot happen: busy only while an ask holds the turn
			return nil, &End{Reason: ReasonInternal}
		case p.hasExited(), differs:
			m.dropAndStopLocked(p)
			p = nil
		}
	}
	if p != nil {
		return p, nil
	}
	p, err := m.spawnLocked(s)
	if err != nil {
		return nil, &End{Reason: ReasonSpawn + ": " + err.Error()}
	}
	m.procs[req.Key] = p
	return p, nil
}

// spawnLocked starts a session for the spec. It does not wait for the
// backend to initialise. m.mu is held.
func (m *Manager) spawnLocked(s spawnSpec) (*warmProc, error) {
	req := s.req
	ws, err := s.w.Warm(context.Background(), backend.WarmRequest{
		Request: backend.Request{Mode: req.Mode, SessionID: req.SessionID, Resume: req.Resume, Model: req.Model, NoMCP: req.NoMCP,
			Settings: req.Settings},
		Cwd: req.Cwd, Env: backend.WithInTurn(s.env)})
	if err != nil {
		return nil, err
	}
	p := &warmProc{key: req.Key, backend: req.Backend, s: ws, fp: s.fp, mode: req.Mode,
		sessionID: ws.SessionID(), spawnID: req.SessionID, resumed: req.Resume, lastUsed: m.o.Now()}
	m.live++
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		<-ws.Done()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.live--
		// an idle session that ended (crash, bad --resume, OOM) is forgotten
		// at once; a busy one is handled by its turn
		if !p.busy {
			m.dropAndStopLocked(p)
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
// stopping go together, so a session is stopped once). m.mu is held.
func (m *Manager) dropAndStopLocked(p *warmProc) {
	if m.dropLocked(p) {
		m.stop(p)
	}
}

// stop closes a dropped session in the background.
func (m *Manager) stop(p *warmProc) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.closeSession(p)
	}()
}

// closeSession closes p's session (only the first call acts; later ones wait
// for it) and returns what Close returned.
func (m *Manager) closeSession(p *warmProc) error {
	p.closeOnce.Do(func() { p.closeErr = p.s.Close() })
	return p.closeErr
}

// Warm makes sure a session exists for req.Key (starting or replacing it as
// Ask would) and returns without waiting for the backend to initialise.
//
// While an ask holds the conversation's turn (one runs or waits) Warm
// changes nothing and answers OK with ReasonBusy: the asks run in order,
// and each replaces the session when it is idle and differs, as Ask always
// does. (The client then forgets a pending id it just made up: the running
// turn uses another one.)
//
// Warm never changes the mode of an existing session: an unverified change
// could leave a turn running in the wrong mode, and only the ask owning the
// session may wait for the backend's confirmation. A differing mode is
// applied (and verified) by the next Ask, which carries its mode anyway;
// status keeps showing the mode in force.
func (m *Manager) Warm(req Request) End {
	s, end := m.prepare(req)
	if end != nil {
		return *end
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.draining {
		return End{Reason: ReasonUpgrading}
	}
	if m.closed {
		return End{Reason: ReasonShuttingDown}
	}
	if m.queues[req.Key] != nil {
		if p := m.procs[req.Key]; p != nil {
			return End{OK: true, Reason: ReasonBusy, SessionID: p.sessionID}
		}
		return End{OK: true, Reason: ReasonBusy}
	}
	p, end := m.ensureLocked(s)
	if end != nil {
		return *end
	}
	p.lastUsed = m.o.Now()
	return End{OK: true, SessionID: p.sessionID}
}

// Drop stops and forgets key's session if it is idle (no ask holds or
// waits for the conversation's turn; else ReasonBusy).
func (m *Manager) Drop(key string) End {
	if key == "" {
		return badRequest("missing key")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.procs[key]
	switch {
	case m.queues[key] != nil:
		return End{Reason: ReasonBusy}
	case p == nil:
		return End{OK: true, Reason: ReasonNotRunning}
	}
	m.dropAndStopLocked(p)
	return End{OK: true}
}

// reasonClientGone ends an ask whose client went away before the turn was sent;
// the End carrying it is never delivered.
const reasonClientGone = "client gone"

// Ask runs one turn on req.Key's warm session, calling emit for every event
// as it arrives. Turns of one conversation run one at a time, in arrival
// order: Ask first waits for the turns before it (until ctx ends). If ctx ends (client gone) or emit fails, the turn is
// interrupted and drained; the session stays warm. See End for the result.
//
// Mode: if the session runs in another mode, Ask changes it and waits
// (SetModeTimeout) for the backend's confirmation. If the backend refuses
// (Claude refuses bypassPermissions on a process not launched with it) or
// does not answer, the session is ended and a new one started in the
// requested mode, resuming the conversation (or presetting it again if no
// turn ran yet); if that fails the ask ends with ReasonModeChangeFailed and
// no turn is sent.
//
// Unknown session: when a session started with Resume reports
// ErrUnknownSession, the error is not forwarded, the session is dropped and
// End{Reason: ReasonUnknownSession} is returned; the client then forgets the
// stored id and retries with a new preset id, like the cold path.
func (m *Manager) Ask(ctx context.Context, req Request, emit func(event.Event) error) End {
	return m.ask(ctx, req, askHooks{}, emit)
}

// askHooks are the callbacks of an ask besides its events (nil ones are
// skipped). If one fails, nothing is sent to the backend.
type askHooks struct {
	// queued: the request is valid but another turn of the conversation
	// runs (or waits); this one waits for it. Not called otherwise.
	queued func() error
	// accepted: the ask holds the conversation's turn and its session slot
	// is reserved (before any backend start-up or mode change). turn
	// identifies it for InterruptTurn.
	accepted func(turn uint64) error
	// sent: right before the turn is sent to the backend.
	sent func() error
}

// ask is Ask with hooks.
func (m *Manager) ask(ctx context.Context, req Request, hk askHooks, emit func(event.Event) error) End {
	accepted, sent := hk.accepted, hk.sent
	s, end := m.prepare(req)
	if end != nil {
		return *end
	}
	if end := m.takeTurn(ctx, req.Key, hk.queued); end != nil {
		return *end
	}
	if m.afterTakeTurn != nil {
		m.afterTakeTurn()
	}
	m.mu.Lock()
	if m.draining {
		// the upgrade came after we took the turn but before it started:
		// start nothing here (not even a session); hold like any other
		// (queued again so the client applies no accept timeout)
		m.releaseTurnLocked(req.Key)
		m.mu.Unlock()
		return *m.hold(ctx, hk.queued)
	}
	// runs after endTurn below: the next ask finds the session idle
	defer m.releaseTurn(req.Key)
	p, end := m.ensureLocked(s)
	if end != nil {
		m.mu.Unlock()
		return *end
	}
	m.nextTurn++
	turn := m.nextTurn
	m.beginLocked(p, turn)
	needMode := p.mode != req.Mode
	m.mu.Unlock()
	defer func() {
		if p != nil {
			m.endTurn(p)
		}
	}()
	if accepted != nil {
		if err := accepted(turn); err != nil {
			return End{Reason: reasonClientGone}
		}
	}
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
	// Last look before the turn is sent: a client that closed meanwhile
	// (for instance one that gave up waiting for accepted) gets no turn.
	if ctx.Err() != nil {
		return End{Reason: reasonClientGone}
	}
	// Nor does a session the interrupt watchdog killed meanwhile: its
	// process may not have ended yet, and a turn must not reach it.
	m.mu.Lock()
	killed := p.killed
	m.mu.Unlock()
	if killed {
		return m.died(p)
	}
	return m.runTurn(ctx, p, req.Prompt, emit)
}

func (m *Manager) beginLocked(p *warmProc, turn uint64) {
	p.busy, p.turnSent, p.interrupting, p.killed = true, false, false, false
	p.turn = turn
	p.turnDone = make(chan struct{})
}

// endTurn releases p after a turn. A session that ended meanwhile is
// dropped (the waiter left it alone while it was busy).
func (m *Manager) endTurn(p *warmProc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.busy = false
	p.lastUsed = m.o.Now()
	close(p.turnDone)
	if p.hasExited() {
		m.dropLocked(p)
		m.stop(p)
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

// changeMode switches busy p to s.req.Mode and returns the session the turn
// runs on: p itself once the backend confirmed the change, else a new busy
// session started in that mode (p is released and closed). On failure p is
// released and (nil, End) returned.
func (m *Manager) changeMode(p *warmProc, s spawnSpec) (*warmProc, *End) {
	mode := s.req.Mode
	ctx, cancel := context.WithTimeout(context.Background(), m.o.SetModeTimeout)
	err := p.s.SetMode(ctx, mode)
	cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		p.mode = mode
		return p, nil
	}
	why := err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		why = "backend did not confirm within " + m.o.SetModeTimeout.String()
	}
	// Refused or unconfirmed: the old mode may still be in force. Replace
	// the session; the new one starts in the mode.
	resume := p.resumed || p.turns > 0
	sid := p.sessionID
	interrupted := p.interrupting
	turn := p.turn
	p.busy = false
	close(p.turnDone)
	m.dropAndStopLocked(p)
	if interrupted {
		// interrupted while we waited (the watchdog may have killed it);
		// the turn was never sent, start nothing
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
	m.beginLocked(np, turn)
	return np, nil
}

// runTurn sends the turn and streams its events.
func (m *Manager) runTurn(ctx context.Context, p *warmProc, prompt string, emit func(event.Event) error) End {
	events, err := p.s.Turn(context.Background(), backend.TurnRequest{Prompt: prompt})
	if err != nil {
		return m.died(p)
	}
	// An interrupt requested since the last pre-send check was held back
	// (interruptTurn); the turn is queued now, so it can follow it.
	m.mu.Lock()
	p.turnSent = true
	held := p.interrupting
	m.mu.Unlock()
	if held {
		_ = p.s.Interrupt()
	}
	var sid string
	var term event.Event
	emitting := true
	done := ctx.Done()
	for events != nil {
		select {
		case <-done:
			done, emitting = nil, false
			m.interruptTurn(p, 0)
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
						m.interruptTurn(p, 0)
					}
				}
			}
		}
	}
	if term == nil {
		return m.died(p)
	}
	if e, ok := term.(event.Error); ok && e.Kind == event.ErrUnknownSession && p.resumed {
		m.mu.Lock()
		m.dropAndStopLocked(p)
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

// died handles a session that ended mid-turn: drop it, close it and report
// how its process ended.
func (m *Manager) died(p *warmProc) End {
	m.mu.Lock()
	m.dropLocked(p)
	killed := p.killed
	m.mu.Unlock()
	err := m.closeSession(p)
	if killed {
		return End{Reason: ReasonKilled}
	}
	var ee *backend.ExitError
	if errors.As(err, &ee) {
		return End{Reason: "backend " + ee.Error()} // ReasonExited + details
	}
	return End{Reason: ReasonExited}
}

// interruptTurn requests an interrupt once per turn: it first starts the
// watchdog that kills the session (and drops it) if the ask has not ended
// within InterruptTimeout, then asks the session to interrupt. Before the
// turn was handed to the session the interrupt is held back: either the
// pre-send check sees it and no turn is sent, or runTurn sends it right
// after the turn (a backend ignores an interrupt that precedes its turn).
// turn != 0 limits it to that turn. It never blocks the caller.
func (m *Manager) interruptTurn(p *warmProc, turn uint64) {
	m.mu.Lock()
	if !p.busy || p.interrupting || turn != 0 && p.turn != turn {
		m.mu.Unlock()
		return
	}
	p.interrupting = true
	td, sent := p.turnDone, p.turnSent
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
			stuck := p.turnDone == td && p.busy
			if stuck {
				p.killed = true
				m.dropLocked(p)
			}
			m.mu.Unlock()
			if stuck {
				p.s.Kill() // at once, whatever phase the ask is in
				m.stop(p)
			}
		}
	}()
	if sent {
		_ = p.s.Interrupt()
	}
}

// Interrupt interrupts the turn running on key, if any.
func (m *Manager) Interrupt(key string) End { return m.InterruptTurn(key, 0) }

// InterruptTurn interrupts the turn running on key if it is turn (the id
// its ask was accepted with; 0: whichever runs). An interrupt that arrives
// after its turn ended never reaches the next queued turn.
func (m *Manager) InterruptTurn(key string, turn uint64) End {
	m.mu.Lock()
	p := m.procs[key]
	busy := p != nil && p.busy && (turn == 0 || p.turn == turn)
	m.mu.Unlock()
	if !busy {
		return End{OK: true, Reason: ReasonNotRunning}
	}
	m.interruptTurn(p, turn)
	return End{OK: true}
}

// Status lists the warm sessions, sorted by key. It never includes a
// session's environment.
func (m *Manager) Status() []ProcInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.o.Now()
	out := make([]ProcInfo, 0, len(m.procs))
	for _, p := range m.procs {
		queued := 0
		if q := m.queues[p.key]; q != nil {
			queued = len(q.waiting)
		}
		out = append(out, ProcInfo{Key: p.key, Backend: p.backend, Mode: p.mode, SessionID: p.sessionID,
			IdleSeconds: int(now.Sub(p.lastUsed) / time.Second), Busy: p.busy, Queued: queued, PID: p.s.PID()})
	}
	slices.SortFunc(out, func(a, b ProcInfo) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// Reap stops sessions idle for at least Idle and reports whether the
// daemon should exit (no sessions for at least Idle).
func (m *Manager) Reap() (exit bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.o.Now()
	for _, p := range m.procs {
		if !p.busy && now.Sub(p.lastUsed) >= m.o.Idle {
			m.dropAndStopLocked(p)
		}
	}
	return len(m.procs) == 0 && now.Sub(m.emptySince) >= m.o.Idle
}

// requestStop asks Serve to shut down (the stop op).
func (m *Manager) requestStop() { m.stop1.Do(func() { close(m.stopc) }) }

// Upgrade starts the drain in place (the upgrade op): no turn starts any
// more (asks are held, see hold; warm answers ReasonUpgrading), running
// turns go on (interrupt and status still work), idle sessions are stopped
// at once. Serve exits once no ask holds a turn (drainedc), or kills what is
// left after DrainTimeout. A second call does nothing.
func (m *Manager) Upgrade() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.draining || m.closed {
		return
	}
	m.draining = true
	close(m.drainc)
	for _, p := range m.procs {
		if !p.busy && m.queues[p.key] == nil {
			m.dropAndStopLocked(p)
		}
	}
	m.checkDrainedLocked()
}

// checkDrainedLocked closes drainedc once draining and no ask holds a turn.
// m.mu is held.
func (m *Manager) checkDrainedLocked() {
	if m.draining && !m.drained && len(m.queues) == 0 {
		m.drained = true
		close(m.drainedc)
	}
}

func (m *Manager) isDraining() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.draining
}

// shutdown refuses new sessions and closes all current ones; with kill, a
// session running a turn is killed at once (the drain deadline). Queued and
// held asks are answered only by wake.
func (m *Manager) shutdown(kill bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, p := range m.procs {
		if kill && p.busy {
			p.s.Kill()
		}
		m.dropAndStopLocked(p)
	}
}

// awaitSessions waits (at most d) until every started session has ended.
func (m *Manager) awaitSessions(d time.Duration) {
	deadline := time.Now().Add(d)
	for m.running() > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
}

// wake answers the asks still queued (ReasonShuttingDown) or held
// (ReasonUpgrading).
func (m *Manager) wake() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.woken {
		m.woken = true
		close(m.closedc)
	}
}

// wait blocks until every background goroutine has finished.
func (m *Manager) wait() { m.wg.Wait() }

// Close stops all sessions and waits for them. Only for a Manager used
// without Serve (Serve shuts its manager down itself).
func (m *Manager) Close() {
	m.shutdown(false)
	m.wake()
	m.wait()
}

// running is the number of started sessions not yet ended.
func (m *Manager) running() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.live
}
