package daemon

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/vitahoang/cli-agent/internal/event"
)

// requestTimeout bounds how long a client may take to send its request line.
const requestTimeout = 10 * time.Second

// Accept back-off on temporary errors (EMFILE, ENFILE, ...).
const (
	acceptRetryMin = 5 * time.Millisecond
	acceptRetryMax = time.Second
)

// Serve accepts connections on ln (one goroutine each, one request per
// connection) until ctx ends, a stop request arrives, the listener fails,
// mgr has held no process for its idle period, or an upgrade's drain is
// over (no turn left running, or DrainTimeout passed: the turns left are
// killed and their connections closed without an End frame). Temporary
// accept errors (out of file descriptors) are retried with back-off. It
// then closes ln, stops every warm process (stdin closed, group killed
// after the grace period) and waits for them to end, answers the asks
// still queued or held, closes open connections and waits for all its
// goroutines before returning. Serve returns nil except on a listener
// failure.
func Serve(ctx context.Context, ln net.Listener, mgr *Manager) error {
	return ServeHooks(ctx, ln, mgr, Hooks{})
}

// ServeHooks is Serve with callbacks (see Hooks).
func ServeHooks(ctx context.Context, ln net.Listener, mgr *Manager, h Hooks) error {
	s := &server{m: mgr, hooks: h, conns: map[net.Conn]struct{}{}, running: map[*conn]struct{}{}}
	acceptErr := make(chan error, 1)
	quit := make(chan struct{})
	go func() {
		var delay time.Duration
		for {
			c, err := ln.Accept()
			if err != nil {
				var te interface{ Temporary() bool }
				if errors.As(err, &te) && te.Temporary() {
					delay = min(max(2*delay, acceptRetryMin), acceptRetryMax)
					select {
					case <-time.After(delay):
						continue
					case <-quit:
					}
				}
				acceptErr <- err
				return
			}
			delay = 0
			if !s.track(c) {
				c.Close()
				continue
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer s.untrack(c)
				s.handle(c)
			}()
		}
	}()

	tick := mgr.o.ReapTick
	if tick == nil {
		t := time.NewTicker(DefaultReapEvery)
		defer t.Stop()
		tick = t.C
	}
	var err error
	accepting, expired := true, false
	drainc := mgr.drainc
	var deadline <-chan time.Time
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-mgr.stopc:
			break loop
		case <-tick:
			if mgr.Reap() {
				break loop
			}
		case <-drainc: // upgrade: the drain began
			drainc = nil
			t := time.NewTimer(mgr.o.DrainTimeout)
			defer t.Stop()
			deadline = t.C
		case <-mgr.drainedc: // no turn left
			break loop
		case <-deadline:
			expired = true
			break loop
		case err = <-acceptErr:
			accepting = false
			break loop
		}
	}
	close(quit)
	ln.Close()
	if accepting {
		if e := <-acceptErr; err == nil && !errors.Is(e, net.ErrClosed) {
			var te interface{ Temporary() bool }
			if !errors.As(e, &te) || !te.Temporary() {
				err = e
			}
		}
	}
	if expired {
		// the turns still running lose their connection (exit 1 in the
		// client: the turn may have had effects) and are killed
		s.dropRunning()
	}
	mgr.shutdown(expired)
	// Before anyone is told to retry, this daemon's processes are gone:
	// its successor never runs a session one of them still holds.
	mgr.awaitSessions(sessionsGoneWait)
	mgr.wake()
	s.closeAll()
	s.wg.Wait()
	mgr.wait()
	return err
}

type server struct {
	m       *Manager
	hooks   Hooks
	wg      sync.WaitGroup
	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	running map[*conn]struct{} // asks whose turn started (accepted)
	closed  bool
}

// dropRunning closes the connection of every ask whose turn started: its
// client sees a lost connection, never an End frame.
func (s *server) dropRunning() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.running {
		c.Conn.Close()
	}
}

func (s *server) track(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.conns[c] = struct{}{}
	return true
}

func (s *server) untrack(c net.Conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
	c.Close()
}

func (s *server) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// closeAll wakes every connection's pending read: ones still waiting for a
// request get ReasonShuttingDown; a streaming ask sees its client "gone",
// which interrupts the turn while the process is being stopped.
func (s *server) closeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for c := range s.conns {
		_ = c.SetReadDeadline(time.Now())
	}
}

// conn is one client connection, used by its handler goroutine only.
// After any failed write the connection is closed and nothing more is
// written (in particular no End frame: a client that stalled for
// WriteTimeout gets EOF instead).
type conn struct {
	net.Conn
	timeout     time.Duration
	dead, ended bool
}

var errConnDead = errors.New("daemon: connection closed after a failed write")

func (c *conn) send(f Frame) error {
	if c.dead {
		return errConnDead
	}
	_ = c.SetWriteDeadline(time.Now().Add(c.timeout))
	if err := WriteFrame(c.Conn, f); err != nil {
		c.dead = true
		c.Conn.Close()
		return err
	}
	return nil
}

// end writes the End frame, once.
func (c *conn) end(e End) {
	if c.ended {
		return
	}
	c.ended = true
	_ = c.send(Frame{End: &e})
}

func (s *server) handle(nc net.Conn) {
	c := &conn{Conn: nc, timeout: s.m.o.WriteTimeout}
	defer func() {
		// A daemon bug must not take every warm session down with it. The
		// panic value may carry request data (a prompt), so it is not
		// logged or sent; the client falls back to the cold path.
		if r := recover(); r != nil {
			c.end(End{Reason: ReasonInternal})
		}
	}()
	if uid, err := s.m.o.PeerUID(nc); err != nil || uid != s.m.o.UID {
		c.end(End{Reason: ReasonForbidden})
		return
	}
	_ = nc.SetReadDeadline(time.Now().Add(requestTimeout))
	br := bufio.NewReader(nc)
	req, err := ReadRequest(br)
	if err != nil {
		switch {
		case s.isClosed():
			c.end(End{Reason: ReasonShuttingDown})
		case !errors.Is(err, io.EOF):
			c.end(badRequest("%v", err))
		}
		return
	}
	// upgrade is the one op accepted whatever the version: a client of
	// another protocol may still replace this daemon by draining it
	if req.V != Version && req.Op != OpUpgrade {
		c.end(End{Reason: ReasonVersion, V: Version})
		return
	}
	_ = nc.SetReadDeadline(time.Time{})
	switch req.Op {
	case OpWarm:
		if s.hooks.OnWarm != nil {
			s.hooks.OnWarm(req.Env)
		}
		c.end(s.m.Warm(req))
	case OpAsk:
		s.ask(c, br, req)
	case OpInterrupt:
		c.end(s.m.InterruptTurn(req.Key, req.Turn))
	case OpDrop:
		c.end(s.m.Drop(req.Key))
	case OpStatus:
		st := &StatusReply{Processes: s.m.Status(), Draining: s.m.isDraining()}
		if b := s.m.o.Build; b != (Build{}) {
			st.Build = &b
		}
		if c.send(Frame{Status: st}) == nil {
			c.end(End{OK: true})
		}
	case OpUpgrade:
		c.end(End{OK: true})
		s.m.Upgrade()
	case OpStop:
		c.end(End{OK: true})
		s.m.requestStop()
	default:
		c.end(badRequest("unknown op %q", req.Op))
	}
}

// ask streams one turn: {"queued":true} at once if another turn of the
// conversation runs or waits, {"accepted":true,"turn":N} once its turn
// starts and the slot is reserved,
// {"sent":true} right before the turn is written to the backend, the
// events, then End. Anything the client sends after its request, or the
// client closing its end (including a half-close), counts as a disconnect
// and interrupts the turn; so does a failed frame write (the connection is
// then closed and End never written).
func (s *server) ask(c *conn, br *bufio.Reader, req Request) {
	ctx, cancel := context.WithCancel(context.Background())
	var watch sync.WaitGroup
	watch.Add(1)
	go func() {
		defer watch.Done()
		_, _ = br.ReadByte()
		cancel()
	}()
	hooks := askHooks{
		queued: func() error { return c.send(Frame{Queued: true}) },
		accepted: func(turn uint64) error {
			s.mu.Lock()
			s.running[c] = struct{}{}
			s.mu.Unlock()
			return c.send(Frame{Accepted: true, Turn: turn})
		},
		sent: func() error { return c.send(Frame{Sent: true}) },
	}
	defer func() {
		s.mu.Lock()
		delete(s.running, c)
		s.mu.Unlock()
	}()
	end := s.m.ask(ctx, req, hooks, func(e event.Event) error {
		f, err := EncodeEvent(e)
		if err != nil || f == nil {
			return nil // nothing the client could decode; skip it
		}
		if err := c.send(Frame{Event: f}); err != nil {
			return fmt.Errorf("client gone: %w", err)
		}
		return nil
	})
	c.end(end)
	_ = c.SetReadDeadline(time.Now()) // release the watcher
	watch.Wait()
	cancel()
}
