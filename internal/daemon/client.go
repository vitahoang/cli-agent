package daemon

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/vitahoang/cli-agent/internal/event"
)

const (
	dialTimeout  = time.Second
	spawnWait    = time.Second // how long Ensure polls for a freshly spawned daemon
	spawnPoll    = 10 * time.Millisecond
	shortTimeout = 2 * time.Second // control requests (interrupt, status, stop, warm, drop)
)

// ErrConnection means the exchange with the daemon broke off before its end
// frame (the daemon died, or the connection failed).
var ErrConnection = errors.New("daemon: connection lost")

// Dial connects to the daemon's socket.
// It first requires the socket's folder to be ours and private, and after
// connecting that the listener runs as our uid (see ErrUnsafeSocketDir,
// ErrUnsafePeer).
func Dial(socket string) (net.Conn, error) {
	if err := checkSocketDir(socket, false); err != nil {
		return nil, err
	}
	c, err := net.DialTimeout("unix", socket, dialTimeout)
	if err != nil {
		return nil, err
	}
	if err := checkPeer(c); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// Ensure makes sure a daemon answers on socket. If connecting fails it takes
// the spawn lock (<socket dir>/spawn.lock) so concurrent shells start only
// one daemon, retries the connection, and otherwise calls spawn and polls the
// socket for up to one second.
func Ensure(ctx context.Context, socket string, spawn func() error) error {
	return EnsureWithin(ctx, socket, spawn, spawnWait)
}

// RestartWait is how long EnsureWithin polls while an old daemon is still
// stopping (after a stop, at the end of an upgrade's drain): the new daemon
// may wait up to lockWait (7 s) for the old one to release the daemon lock.
const RestartWait = 8 * time.Second

// EnsureWithin is Ensure polling a freshly spawned daemon for up to wait,
// or up to RestartWait while the daemon lock is held (an old daemon that
// closed its socket is still stopping its processes, or the new one is
// about to listen): giving up then would run the turn cold next to a
// process that may still hold its session.
// handoverGrace is how long Ensure keeps polling after the daemon lock was
// last seen held, so the gap between the old daemon letting go and its
// successor taking the lock and listening is not mistaken for a failure.
const handoverGrace = 2 * time.Second

func EnsureWithin(ctx context.Context, socket string, spawn func() error, wait time.Duration) error {
	if err := checkSocketDir(socket, false); err != nil {
		return err
	}
	if c, err := Dial(socket); err == nil {
		c.Close()
		return nil
	}
	dir := filepath.Dir(socket)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := checkSocketDir(socket, true); err != nil {
		return err
	}
	unlock, err := lockSpawn(ctx, filepath.Join(dir, "spawn.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	if c, err := Dial(socket); err == nil {
		c.Close()
		return nil
	}
	if err := spawn(); err != nil {
		return err
	}
	start := time.Now()
	deadline := start.Add(wait)
	var lastHeld time.Time // when a daemon (old or successor) last held daemon.lock
	for {
		c, err := Dial(socket)
		if err == nil {
			c.Close()
			return nil
		}
		now := time.Now()
		if daemonLockHeld(dir) {
			lastHeld = now
		}
		// Past our own wait, keep polling (up to RestartWait) while a daemon
		// holds the lock, and for handoverGrace after it let go: the old
		// daemon releases the lock before its successor takes it and listens.
		handingOver := !lastHeld.IsZero() && now.Sub(lastHeld) < handoverGrace
		if now.After(deadline) && (now.After(start.Add(RestartWait)) || (!daemonLockHeld(dir) && !handingOver)) {
			return fmt.Errorf("daemon did not start: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(spawnPoll):
		}
	}
}

// Client talks to the daemon on Socket, one connection per request.
type Client struct {
	Socket string
	// AcceptTimeout bounds the wait for an ask's first frame (queued or
	// accepted, which the daemon sends before any backend start-up); zero
	// means DefaultAcceptTimeout. There is no timeout after it: an ask may
	// wait in the queue, and a turn may be long, as long as they need.
	AcceptTimeout time.Duration
}

// DefaultAcceptTimeout is the liveness timeout for an ask's first frame.
const DefaultAcceptTimeout = 3 * time.Second

// ErrNotAccepted means the daemon took the connection but sent nothing
// within the accept timeout (it is wedged); no turn was started.
var ErrNotAccepted = fmt.Errorf("%w: daemon did not accept the request in time", ErrConnection)

// Drop asks the daemon to forget key's warm process (errors are the caller's
// to ignore). ctx can shorten the usual control-request timeout.
func (c Client) Drop(ctx context.Context, key string) (End, error) {
	return c.simple(ctx, Request{V: Version, Op: OpDrop, Key: key}, nil)
}

// AskHandler receives an ask's frames as they arrive, in order (nil funcs
// are skipped). Queued means another turn of the conversation runs first:
// the daemon is alive and the ask waits, without a time limit, for
// Accepted (its turn started; turn identifies it for InterruptTurn). Sent
// means the turn is being written to the backend: from then on it may be
// running, and must not be sent again.
type AskHandler struct {
	Queued   func()
	Accepted func(turn uint64)
	Sent     func()
	Event    func(event.Event)
}

// Ask sends req (which must have Op ask) and calls h for each frame, in
// order, until the end frame. If ctx ends first the connection is
// closed (the daemon interrupts the turn) and ctx.Err() is returned. The
// connection is never half-closed. To interrupt a turn while still waiting
// for its result use Interrupt on a second connection.
func (c Client) Ask(ctx context.Context, req Request, h AskHandler) (End, error) {
	req.V = Version
	conn, err := Dial(c.Socket)
	if err != nil {
		return End{}, fmt.Errorf("%w: %w", ErrConnection, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	end, err := c.ask(conn, req, h)
	if ctx.Err() != nil {
		return End{}, ctx.Err()
	}
	return end, err
}

// Warm asks the daemon to prepare a warm process (it returns without
// waiting for the backend to initialise).
func (c Client) Warm(ctx context.Context, req Request) (End, error) {
	req.V, req.Op = Version, OpWarm
	return c.simple(ctx, req, nil)
}

// Interrupt interrupts the turn running on key (a no-op if none).
func (c Client) Interrupt(key string) (End, error) { return c.InterruptTurn(key, 0) }

// InterruptTurn interrupts key's turn if it is turn (from Accepted; 0: any).
func (c Client) InterruptTurn(key string, turn uint64) (End, error) {
	return c.simple(context.Background(), Request{V: Version, Op: OpInterrupt, Key: key, Turn: turn}, nil)
}

// Status lists the warm processes.
func (c Client) Status() ([]ProcInfo, error) {
	var procs []ProcInfo
	_, err := c.simple(context.Background(), Request{V: Version, Op: OpStatus}, func(f Frame) error {
		if f.Status != nil {
			procs = f.Status.Processes
		}
		return nil
	})
	return procs, err
}

// StatusReply returns the daemon's whole status reply.
func (c Client) StatusReply() (StatusReply, error) {
	var st StatusReply
	end, err := c.simple(context.Background(), Request{V: Version, Op: OpStatus}, func(f Frame) error {
		if f.Status != nil {
			st = *f.Status
		}
		return nil
	})
	if err == nil && !end.OK {
		err = fmt.Errorf("daemon: status refused: %s", end.Reason)
	}
	return st, err
}

// Upgrade asks the daemon to drain in place and exit: it starts no more
// turns, lets the running ones finish (interrupt and status still work),
// then exits. A daemon that does not know the op answers with an error
// (protocol v2: its version error).
func (c Client) Upgrade() (End, error) {
	return c.simple(context.Background(), Request{V: Version, Op: OpUpgrade}, nil)
}

// Stop asks the daemon to exit.
func (c Client) Stop() error {
	end, err := c.simple(context.Background(), Request{V: Version, Op: OpStop}, nil)
	if err == nil && !end.OK {
		err = fmt.Errorf("daemon: stop refused: %s", end.Reason)
	}
	return err
}

func (c Client) simple(ctx context.Context, req Request, onFrame func(Frame) error) (End, error) {
	conn, err := Dial(c.Socket)
	if err != nil {
		return End{}, fmt.Errorf("%w: %w", ErrConnection, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(shortTimeout))
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	return exchange(conn, req, onFrame)
}

// ask writes req, waits (AcceptTimeout) for the first frame (queued or
// accepted), then reads frames without a deadline until the end frame.
func (c Client) ask(conn net.Conn, req Request, h AskHandler) (End, error) {
	if err := writeLine(conn, req); err != nil {
		return End{}, fmt.Errorf("%w: %w", ErrConnection, err)
	}
	t := c.AcceptTimeout
	if t <= 0 {
		t = DefaultAcceptTimeout
	}
	_ = conn.SetReadDeadline(time.Now().Add(t))
	br := bufio.NewReader(conn)
	for first := true; ; first = false {
		f, err := ReadFrame(br)
		if err != nil {
			var ne net.Error
			if first && errors.As(err, &ne) && ne.Timeout() {
				return End{}, ErrNotAccepted
			}
			return End{}, fmt.Errorf("%w: %w", ErrConnection, err)
		}
		if first {
			_ = conn.SetReadDeadline(time.Time{})
		}
		switch {
		case f.End != nil:
			return *f.End, nil
		case f.Queued:
			if h.Queued != nil {
				h.Queued()
			}
		case f.Accepted:
			if h.Accepted != nil {
				h.Accepted(f.Turn)
			}
		case f.Sent:
			if h.Sent != nil {
				h.Sent()
			}
		case f.Event != nil:
			if e, err := DecodeEvent(*f.Event); err == nil && h.Event != nil { // unknown kinds are skipped
				h.Event(e)
			}
		}
	}
}

// exchange writes req and reads frames until the end frame.
func exchange(conn net.Conn, req Request, onFrame func(Frame) error) (End, error) {
	if err := writeLine(conn, req); err != nil {
		return End{}, fmt.Errorf("%w: %w", ErrConnection, err)
	}
	br := bufio.NewReader(conn)
	for {
		f, err := ReadFrame(br)
		if err != nil {
			return End{}, fmt.Errorf("%w: %w", ErrConnection, err)
		}
		if f.End != nil {
			return *f.End, nil
		}
		if onFrame != nil {
			if err := onFrame(f); err != nil {
				return End{}, err
			}
		}
	}
}
