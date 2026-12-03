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
func Dial(socket string) (net.Conn, error) {
	return net.DialTimeout("unix", socket, dialTimeout)
}

// Ensure makes sure a daemon answers on socket. If connecting fails it takes
// the spawn lock (<socket dir>/spawn.lock) so concurrent shells start only
// one daemon, retries the connection, and otherwise calls spawn and polls the
// socket for up to one second.
func Ensure(ctx context.Context, socket string, spawn func() error) error {
	return EnsureWithin(ctx, socket, spawn, spawnWait)
}

// RestartWait is how long EnsureWithin should poll after stopping a daemon
// (version-mismatch restart): the new daemon may wait up to lockWait for
// the old one to release the daemon lock.
const RestartWait = 4 * time.Second

// EnsureWithin is Ensure polling a freshly spawned daemon for up to wait.
func EnsureWithin(ctx context.Context, socket string, spawn func() error, wait time.Duration) error {
	if c, err := Dial(socket); err == nil {
		c.Close()
		return nil
	}
	dir := filepath.Dir(socket)
	if err := os.MkdirAll(dir, 0o700); err != nil {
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
	deadline := time.Now().Add(wait)
	for {
		c, err := Dial(socket)
		if err == nil {
			c.Close()
			return nil
		}
		if time.Now().After(deadline) {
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
	// AcceptTimeout bounds the wait for an ask's first frame (the accepted
	// frame, which the daemon sends before any backend start-up); zero means
	// DefaultAcceptTimeout. There is no timeout after it: a turn may be long.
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
// are skipped). Sent means the turn is being written to the backend: from
// then on it may be running, and must not be sent again.
type AskHandler struct {
	Accepted func()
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
		return End{}, fmt.Errorf("%w: %v", ErrConnection, err)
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
func (c Client) Interrupt(key string) (End, error) {
	return c.simple(context.Background(), Request{V: Version, Op: OpInterrupt, Key: key}, nil)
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
		return End{}, fmt.Errorf("%w: %v", ErrConnection, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(shortTimeout))
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	return exchange(conn, req, onFrame)
}

// ask writes req, waits (AcceptTimeout) for the first frame, then reads
// frames without a deadline until the end frame.
func (c Client) ask(conn net.Conn, req Request, h AskHandler) (End, error) {
	if err := writeLine(conn, req); err != nil {
		return End{}, fmt.Errorf("%w: %v", ErrConnection, err)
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
			return End{}, fmt.Errorf("%w: %v", ErrConnection, err)
		}
		if first {
			_ = conn.SetReadDeadline(time.Time{})
		}
		switch {
		case f.End != nil:
			return *f.End, nil
		case f.Accepted:
			if h.Accepted != nil {
				h.Accepted()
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
		return End{}, fmt.Errorf("%w: %v", ErrConnection, err)
	}
	br := bufio.NewReader(conn)
	for {
		f, err := ReadFrame(br)
		if err != nil {
			return End{}, fmt.Errorf("%w: %v", ErrConnection, err)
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
