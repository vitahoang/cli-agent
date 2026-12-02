package daemon

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	DefaultWriteTimeout     = 10 * time.Second
	stderrLimit             = 8 << 10
	waitDelay               = 2 * time.Second
)

// Options configures a Manager (and the Serve loop that runs it). Zero values
// take the defaults.
type Options struct {
	// Idle: a warm process unused this long is stopped; the daemon exits
	// after holding none for this long.
	Idle time.Duration
	// InterruptTimeout: after sending an interrupt, how long the turn may
	// take to end before the process group is killed and dropped.
	InterruptTimeout time.Duration
	// StopGrace: after closing a process's stdin, how long before SIGKILL.
	StopGrace time.Duration
	// WriteTimeout bounds each frame written to a client.
	WriteTimeout time.Duration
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
type Manager struct {
	o Options

	mu         sync.Mutex
	procs      map[string]*warmProc
	emptySince time.Time
	closed     bool
	live       int // spawned processes not yet waited for

	wg    sync.WaitGroup // background goroutines (waiters, stoppers, watchdogs)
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

// warmProc is one long-lived backend process.
type warmProc struct {
	key, backend string
	w            backend.Warmer
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	out          *os.File // read end of the child's stdout
	reader       *bufio.Reader
	stderr       *tailBuffer
	exited       chan struct{} // closed once the process was waited for
	exitErr      error         // valid after exited

	wmu sync.Mutex // serialises stdin writes and request ids
	seq int

	// guarded by Manager.mu
	mode, sessionID string // sessionID: the reported id, else spawnID
	spawnID         string // the id the process was started with
	resumed         bool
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
	p.wmu.Lock()
	defer p.wmu.Unlock()
	p.seq++
	return prefix + strconv.Itoa(p.seq)
}

func (p *warmProc) closeStdin() {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_ = p.stdin.Close()
}

func badRequest(format string, a ...any) End {
	return End{Reason: ReasonBadRequest + ": " + fmt.Sprintf(format, a...)}
}

// warmer validates a warm/ask request and finds its backend.
func (m *Manager) warmer(req Request) (backend.Warmer, *End) {
	switch {
	case req.Key == "":
		e := badRequest("missing key")
		return nil, &e
	case req.Mode == "":
		e := badRequest("missing mode")
		return nil, &e
	case !filepath.IsAbs(req.Cwd):
		e := badRequest("cwd must be absolute")
		return nil, &e
	}
	be, ok := m.o.Backends(req.Backend)
	if !ok {
		e := badRequest("unknown backend %q", req.Backend)
		return nil, &e
	}
	w, ok := be.(backend.Warmer)
	if !ok {
		return nil, &End{Reason: ReasonNotWarmable}
	}
	return w, nil
}

// ensureLocked returns the process for req.Key, spawning it if needed. An
// idle process bound to another session (req.SessionID is neither the id it
// was started with nor the one it reported) is replaced. m.mu is held.
func (m *Manager) ensureLocked(req Request, w backend.Warmer) (*warmProc, *End) {
	if m.closed {
		return nil, &End{Reason: ReasonShuttingDown}
	}
	p := m.procs[req.Key]
	if p != nil && req.SessionID != "" && req.SessionID != p.sessionID && req.SessionID != p.spawnID {
		if p.busy {
			return nil, &End{Reason: ReasonBusy}
		}
		m.dropLocked(p)
		m.stop(p, true)
		p = nil
	}
	if p != nil {
		return p, nil
	}
	p, err := m.spawnLocked(req, w)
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

// spawnLocked starts the warm process in its own process group. It does not
// wait for the backend to initialise. m.mu is held.
func (m *Manager) spawnLocked(req Request, w backend.Warmer) (*warmProc, error) {
	inv, err := w.WarmCommand(backend.Request{Mode: req.Mode, SessionID: req.SessionID,
		Resume: req.Resume, Model: req.Model, NoMCP: req.NoMCP})
	if err != nil {
		return nil, &badReqErr{err}
	}
	cmd := exec.Command(inv.Argv[0], inv.Argv[1:]...)
	cmd.Dir = req.Cwd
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
		key: req.Key, backend: req.Backend, w: w, cmd: cmd, stdin: stdin,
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
		close(p.exited)
		m.mu.Lock()
		m.live--
		m.mu.Unlock()
	}()
	return p, nil
}

// dropLocked forgets p (it may still be running). m.mu is held.
func (m *Manager) dropLocked(p *warmProc) {
	if m.procs[p.key] == p {
		delete(m.procs, p.key)
		if len(m.procs) == 0 {
			m.emptySince = m.o.Now()
		}
	}
}

// stop ends a dropped process in the background: graceful closes stdin and
// kills the group after StopGrace; otherwise it kills at once. The stdout
// pipe is closed once the process is gone and no turn is reading it.
func (m *Manager) stop(p *warmProc, graceful bool) {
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

// Warm makes sure a process exists for req.Key and switches its mode if it
// differs (only when no turn is running; the next ask sets it otherwise).
// It returns without waiting for the backend to initialise.
func (m *Manager) Warm(req Request) End {
	w, end := m.warmer(req)
	if end != nil {
		return *end
	}
	m.mu.Lock()
	p, end := m.ensureLocked(req, w)
	if end != nil {
		m.mu.Unlock()
		return *end
	}
	var setMode bool
	if !p.busy && p.mode != req.Mode {
		setMode = true
	}
	m.mu.Unlock()
	if setMode {
		b, err := w.EncodeSetMode(req.Mode, p.nextID("m"))
		if err != nil {
			return badRequest("%v", err)
		}
		m.mu.Lock()
		p.mode = req.Mode
		m.mu.Unlock()
		_ = p.write(b) // a dead process is noticed by the next ask
	}
	return End{OK: true, SessionID: p.sessionID}
}

// Ask runs one turn on req.Key's warm process, calling emit for every event
// as it arrives. If ctx ends (client gone) or emit fails, the turn is
// interrupted and drained; the process stays warm. See End for the result.
//
// Unknown session: when a process started with Resume reports
// ErrUnknownSession, the error is not forwarded, the process is dropped and
// End{Reason: ReasonUnknownSession} is returned; the client then forgets the
// stored id and retries with a new preset id, like the cold path.
func (m *Manager) Ask(ctx context.Context, req Request, emit func(event.Event) error) End {
	w, end := m.warmer(req)
	if end != nil {
		return *end
	}
	m.mu.Lock()
	p, end := m.ensureLocked(req, w)
	if end != nil {
		m.mu.Unlock()
		return *end
	}
	if p.busy {
		m.mu.Unlock()
		return End{Reason: ReasonBusy}
	}
	p.busy, p.interrupting, p.killed = true, false, false
	p.turnDone = make(chan struct{})
	setMode := p.mode != req.Mode
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		p.busy = false
		p.lastUsed = m.o.Now()
		close(p.turnDone)
		m.mu.Unlock()
	}()

	if setMode {
		b, err := w.EncodeSetMode(req.Mode, p.nextID("m"))
		if err != nil {
			return badRequest("%v", err)
		}
		m.mu.Lock()
		p.mode = req.Mode
		m.mu.Unlock()
		if err := p.write(b); err != nil {
			return m.died(p)
		}
	}
	if err := p.write(w.EncodeTurn(req.Prompt)); err != nil {
		return m.died(p)
	}

	events := make(chan event.Event, 16)
	errc := make(chan error, 1)
	go func() {
		errc <- w.ParseTurn(p.reader, events)
		close(events)
	}()
	var sid string
	var term event.Event
	emitting := true
	done := ctx.Done()
	for events != nil {
		select {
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
	if err := <-errc; err != nil || term == nil {
		return m.died(p)
	}
	if e, ok := term.(event.Error); ok && e.Kind == event.ErrUnknownSession && p.resumed {
		m.mu.Lock()
		m.dropLocked(p)
		m.stop(p, true)
		m.mu.Unlock()
		return End{Reason: ReasonUnknownSession}
	}
	m.mu.Lock()
	if sid != "" {
		p.sessionID = sid
	}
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
	m.mu.Lock()
	m.stop(p, false) // closes the pipes once the turn has returned
	m.mu.Unlock()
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

// interruptTurn sends the interrupt control once per turn and starts the
// watchdog that kills the process group if the turn has not ended within
// InterruptTimeout.
func (m *Manager) interruptTurn(p *warmProc) {
	m.mu.Lock()
	if !p.busy || p.interrupting {
		m.mu.Unlock()
		return
	}
	p.interrupting = true
	td := p.turnDone
	m.mu.Unlock()
	_ = p.write(p.w.EncodeInterrupt(p.nextID("i")))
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

// Status lists the warm processes, sorted by key.
func (m *Manager) Status() []ProcInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.o.Now()
	out := make([]ProcInfo, 0, len(m.procs))
	for _, p := range m.procs {
		out = append(out, ProcInfo{Key: p.key, Backend: p.backend, Mode: p.mode, SessionID: p.sessionID,
			IdleSeconds: int(now.Sub(p.lastUsed) / time.Second), Busy: p.busy, PID: p.cmd.Process.Pid})
	}
	sortProcs(out)
	return out
}

func sortProcs(ps []ProcInfo) {
	for i := 1; i < len(ps); i++ {
		for j := i; j > 0 && ps[j].Key < ps[j-1].Key; j-- {
			ps[j], ps[j-1] = ps[j-1], ps[j]
		}
	}
}

// Reap stops processes idle for at least Idle and reports whether the
// daemon should exit (no processes for at least Idle).
func (m *Manager) Reap() (exit bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.o.Now()
	for _, p := range m.procs {
		if !p.busy && now.Sub(p.lastUsed) >= m.o.Idle {
			m.dropLocked(p)
			m.stop(p, true)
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
		m.dropLocked(p)
		m.stop(p, true)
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

// tailBuffer keeps the last stderrLimit bytes written to it.
type tailBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > stderrLimit {
		t.b = t.b[len(t.b)-stderrLimit:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(bytes.ToValidUTF8(t.b, nil))
}
