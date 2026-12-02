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

// Serve accepts connections on ln (one goroutine each, one request per
// connection) until ctx ends, a stop request arrives, the listener fails, or
// mgr has held no process for its idle period. It then closes ln, stops every
// warm process (stdin closed, group killed after the grace period), closes
// open connections and waits for all its goroutines before returning. Serve
// returns nil except on a listener failure.
func Serve(ctx context.Context, ln net.Listener, mgr *Manager) error {
	s := &server{m: mgr, conns: map[net.Conn]struct{}{}}
	acceptErr := make(chan error, 1)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				acceptErr <- err
				return
			}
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
	accepting := true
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
		case err = <-acceptErr:
			accepting = false
			break loop
		}
	}
	ln.Close()
	if accepting {
		if e := <-acceptErr; err == nil && !errors.Is(e, net.ErrClosed) {
			err = e
		}
	}
	mgr.shutdown()
	s.closeAll()
	s.wg.Wait()
	mgr.wait()
	return err
}

type server struct {
	m      *Manager
	wg     sync.WaitGroup
	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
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

// closeAll closes the connections still waiting for a request; connections
// streaming a turn end by themselves once their process is stopped.
func (s *server) closeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for c := range s.conns {
		_ = c.SetReadDeadline(time.Now())
	}
}

func (s *server) send(c net.Conn, f Frame) error {
	_ = c.SetWriteDeadline(time.Now().Add(s.m.o.WriteTimeout))
	return WriteFrame(c, f)
}

func (s *server) end(c net.Conn, e End) { _ = s.send(c, Frame{End: &e}) }

func (s *server) handle(c net.Conn) {
	if uid, err := s.m.o.PeerUID(c); err != nil || uid != s.m.o.UID {
		s.end(c, End{Reason: ReasonForbidden})
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(requestTimeout))
	br := bufio.NewReader(c)
	req, err := ReadRequest(br)
	if err != nil {
		if !errors.Is(err, io.EOF) {
			s.end(c, badRequest("%v", err))
		}
		return
	}
	if req.V != Version {
		s.end(c, End{Reason: ReasonVersion, V: Version})
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	switch req.Op {
	case OpWarm:
		s.end(c, s.m.Warm(req))
	case OpAsk:
		s.ask(c, br, req)
	case OpInterrupt:
		s.end(c, s.m.Interrupt(req.Key))
	case OpStatus:
		if s.send(c, Frame{Status: &StatusReply{Processes: s.m.Status()}}) == nil {
			s.end(c, End{OK: true})
		}
	case OpStop:
		s.end(c, End{OK: true})
		s.m.requestStop()
	default:
		s.end(c, badRequest("unknown op %q", req.Op))
	}
}

// ask streams one turn. Anything the client sends after its request, or the
// client closing its end (including a half-close), counts as a disconnect
// and interrupts the turn.
func (s *server) ask(c net.Conn, br *bufio.Reader, req Request) {
	ctx, cancel := context.WithCancel(context.Background())
	var watch sync.WaitGroup
	watch.Add(1)
	go func() {
		defer watch.Done()
		_, _ = br.ReadByte()
		cancel()
	}()
	end := s.m.Ask(ctx, req, func(e event.Event) error {
		f := EncodeEvent(e)
		if f == nil {
			return nil
		}
		if err := s.send(c, Frame{Event: f}); err != nil {
			return fmt.Errorf("client gone: %w", err)
		}
		return nil
	})
	s.end(c, end)
	_ = c.SetReadDeadline(time.Now()) // release the watcher
	watch.Wait()
	cancel()
}
