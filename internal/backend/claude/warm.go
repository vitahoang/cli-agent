package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
	"github.com/vitahoang/cli-agent/internal/proc"
)

var _ backend.Warmer = (*Claude)(nil)

const (
	// stopGrace: after Close closes a healthy process's stdin, how long it
	// may take to exit before its process group is killed.
	stopGrace = 2 * time.Second
	// writeGrace: how long a turn line may still take to be written once
	// its turn has ended (the backend answered without reading it all).
	writeGrace = 2 * time.Second
	// killReadGrace: once the process was killed or exited, how long its
	// remaining output is still read. A stray process outside its group
	// (an escaped background job) may hold stdout open forever; the read
	// then fails and the turn ends as a dead one.
	killReadGrace = 2 * time.Second
)

// Warm starts `claude -p --input-format stream-json` (Command's argv plus
// that flag) in its own process group, with req.Env and the binary found on
// req.Env's PATH. Turns are sent as stream-json lines on its stdin and read
// from its stdout.
func (c *Claude) Warm(_ context.Context, req backend.WarmRequest) (backend.WarmSession, error) {
	argv, err := c.argv(req.Request, true)
	if err != nil {
		return nil, err
	}
	p, err := proc.StartChild(argv, req.Env, req.Cwd)
	if err != nil {
		return nil, err
	}
	s := &session{c: c, p: p, out: bufio.NewReader(p.Stdout), id: req.SessionID, dead: make(chan struct{})}
	go func() {
		<-p.Done()
		s.markDead()
	}()
	return s, nil
}

// session is a warm Claude process.
//
// Pipes: only the running Turn or SetMode reads stdout. Writes to stdin go
// through wmu, never block the caller (they run in goroutines) and are
// ordered: a turn line is queued before Turn returns, so an interrupt
// requested afterwards is written after it. Stdin is closed without wmu
// (a pollable pipe: Close wakes a blocked Write).
type session struct {
	c   *Claude
	p   *proc.Child
	out *bufio.Reader
	id  string
	wmu sync.Mutex
	seq atomic.Int64

	mu      sync.Mutex
	reading chan struct{} // closed when the current Turn/SetMode stops reading; nil if none
	broken  bool          // killed, or its stream ended mid-turn: Close reports the exit
	closed  bool

	// dead is Done: closed once the process has exited or the session broke
	// (killed), whichever comes first, so its owner drops it at once.
	dead     chan struct{}
	deadOnce sync.Once

	closeOnce sync.Once
	closeErr  error
}

func (s *session) SessionID() string     { return s.id }
func (s *session) PID() int              { return s.p.PID() }
func (s *session) Done() <-chan struct{} { return s.dead }

func (s *session) markDead() { s.deadOnce.Do(func() { close(s.dead) }) }

func (s *session) nextID(prefix string) string {
	return prefix + strconv.FormatInt(s.seq.Add(1), 10)
}

func (s *session) write(b []byte) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, _ = s.p.Stdin.Write(b)
}

// kill ends the process at once; the session is broken.
func (s *session) kill() {
	s.mu.Lock()
	s.broken = true
	s.mu.Unlock()
	s.markDead()
	s.p.Kill()
}

// Kill ends the session at once; see backend.WarmSession.
func (s *session) Kill() { s.kill() }

// claim makes the caller the only reader of stdout. A broken session is
// refused before anything is sent (an exited one is not: what it printed
// before exiting is still read).
func (s *session) claim() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closed:
		return errors.New("claude: session closed")
	case s.broken:
		return errors.New("claude: session broken")
	case s.reading != nil:
		return errors.New("claude: a turn is already running")
	}
	s.reading = make(chan struct{})
	return nil
}

func (s *session) release(broken bool) {
	s.mu.Lock()
	if broken {
		s.broken = true
	}
	close(s.reading)
	s.reading = nil
	s.mu.Unlock()
	if broken {
		s.markDead()
	}
}

// boundRead ends a read of stdout that outlives the process: once the
// session is dead (exited or killed) and the read has not ended within
// killReadGrace, the pipe's read deadline is set so the read fails. Until
// then what the process printed is still read. Call the returned func when
// the read has ended.
func (s *session) boundRead() (ended func()) {
	done := make(chan struct{})
	go func() {
		select {
		case <-s.dead:
		case <-done:
			return
		}
		t := time.NewTimer(killReadGrace)
		defer t.Stop()
		select {
		case <-t.C:
			_ = s.p.Stdout.SetReadDeadline(time.Now())
		case <-done:
		}
	}()
	return func() { close(done) }
}

// Turn writes the turn line from a goroutine while the output is read, so
// neither a process that does not read stdin nor one that fills stdout first
// can block. Cancelling ctx kills the process (a stream cannot be resynced
// mid-turn); its output is still read to the end, for at most
// killReadGrace after it died.
func (s *session) Turn(ctx context.Context, req backend.TurnRequest) (<-chan event.Event, error) {
	if err := s.claim(); err != nil {
		return nil, err
	}
	s.p.ResetStderr() // a death report carries this turn's stderr only
	wrote := make(chan error, 1)
	s.wmu.Lock()
	go func() {
		_, err := s.p.Stdin.Write(encodeTurn(req.Prompt))
		s.wmu.Unlock()
		if err != nil {
			// EPIPE: the process is gone or going. Make sure its stdout
			// ends; what it printed before dying is still read (e.g. a bad
			// --resume's unknown-session result).
			s.p.Kill()
		}
		wrote <- err
	}()
	events := make(chan event.Event, 16)
	go func() {
		defer close(events)
		stop := context.AfterFunc(ctx, s.kill)
		ended := s.boundRead()
		err := parseTurn(s.out, events)
		ended()
		stop()
		select {
		case <-wrote:
		default:
			// The turn ended before its line was fully written: the process
			// is not reading it. A half-written line must not reach a later
			// turn.
			t := time.NewTimer(writeGrace)
			select {
			case <-wrote:
			case <-t.C:
				s.kill()
				<-wrote
			}
			t.Stop()
		}
		if err != nil {
			s.p.Kill() // died mid-turn: its leftovers too
		}
		s.release(err != nil)
	}()
	return events, nil
}

// SetMode sends set_permission_mode and reads stdout until the matching
// control response (other lines are skipped: start-up output, responses to
// earlier requests). A refusal, no answer before ctx ends, or the process
// exiting kills it.
func (s *session) SetMode(ctx context.Context, mode string) error {
	id := s.nextID("m")
	b, err := encodeSetMode(s.c, mode, id)
	if err != nil {
		return err
	}
	if err := s.claim(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() {
		s.kill()
		// wake the read even if a stray process still holds the pipe open
		_ = s.p.Stdout.SetReadDeadline(time.Now())
	})
	go s.write(b) // a failed write shows up as EOF below
	var res error
	for {
		l, err := s.out.ReadBytes('\n')
		if len(l) > 0 {
			if rid, ok, msg, ctl := parseControlResponse(l); ctl && rid == id {
				if !ok {
					res = errors.New("backend refused: " + msg)
				}
				break
			}
		}
		if err != nil {
			res = errors.New("backend exited")
			break
		}
	}
	if !stop() {
		res = fmt.Errorf("backend did not confirm: %w", ctx.Err())
	}
	if res != nil {
		s.kill()
	}
	s.release(res != nil)
	return res
}

// Interrupt writes the interrupt control from a goroutine: the write may be
// stuck behind a turn line the process is not reading.
func (s *session) Interrupt() error {
	go s.write(encodeInterrupt(s.nextID("i")))
	return nil
}

// Close stops a healthy process gracefully (stdin closed, group killed after
// stopGrace) and a broken or exited one at once. The pipes are closed once
// the process is gone and no turn is reading.
func (s *session) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		broken := s.broken || s.p.Exited()
		s.mu.Unlock()
		if broken {
			s.p.Kill()
			<-s.p.Done()
		} else {
			s.p.Stop(stopGrace)
		}
		s.mu.Lock()
		r := s.reading
		s.mu.Unlock()
		if r != nil {
			<-r
		}
		_ = s.p.Stdin.Close()
		_ = s.p.Stdout.Close()
		if broken {
			s.closeErr = &backend.ExitError{Code: s.p.ExitCode(), Stderr: strings.TrimSpace(s.p.Stderr())}
		}
	})
	return s.closeErr
}

func line(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil { // only plain strings and structs are marshalled
		panic(err)
	}
	return append(b, '\n')
}

// encodeTurn returns the stdin line for one user turn.
func encodeTurn(prompt string) []byte {
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	return line(struct {
		Type    string `json:"type"`
		Message msg    `json:"message"`
	}{"user", msg{"user", prompt}})
}

type controlRequest struct {
	Type      string         `json:"type"`
	RequestID string         `json:"request_id"`
	Request   map[string]any `json:"request"`
}

// encodeSetMode returns the control request that switches the permission mode.
func encodeSetMode(c *Claude, mode string, requestID string) ([]byte, error) {
	for _, m := range c.Modes() {
		if m.Name == mode {
			return line(controlRequest{"control_request", requestID,
				map[string]any{"subtype": "set_permission_mode", "mode": mode}}), nil
		}
	}
	return nil, fmt.Errorf("claude: unknown mode %q", mode)
}

// encodeInterrupt returns the control request that interrupts the running turn.
func encodeInterrupt(requestID string) []byte {
	return line(controlRequest{"control_request", requestID, map[string]any{"subtype": "interrupt"}})
}

// parseControlResponse recognises the CLI's answer to a control request:
//
//	{"type":"control_response","response":{"subtype":"success","request_id":"z","response":{"mode":"plan"}}}
//	{"type":"control_response","response":{"subtype":"error","request_id":"x","error":"Cannot set …","error_code":"bypass_not_launched"}}
//
// (testdata/warm_setmode_error.jsonl, Claude Code 2.1.334). Only subtype
// "success" is ok; an error's message is "<error> (<error_code>)". Any
// other line has isControl false.
func parseControlResponse(l []byte) (requestID string, ok bool, errMsg string, isControl bool) {
	var v struct {
		Type     string `json:"type"`
		Response *struct {
			Subtype   string `json:"subtype"`
			RequestID string `json:"request_id"`
			Error     string `json:"error"`
			ErrorCode string `json:"error_code"`
		} `json:"response"`
	}
	if json.Unmarshal(l, &v) != nil || v.Type != "control_response" || v.Response == nil {
		return "", false, "", false
	}
	r := v.Response
	if r.Subtype == "success" {
		return r.RequestID, true, "", true
	}
	msg := r.Error
	if r.ErrorCode != "" {
		if msg != "" {
			msg += " "
		}
		msg += "(" + r.ErrorCode + ")"
	}
	if msg == "" {
		msg = "control request failed (subtype " + strconv.Quote(r.Subtype) + ")"
	}
	return r.RequestID, false, msg, true
}

// parseTurn reads exactly one turn from a continuous stream and sends the
// same events as Parse. It returns right after the turn's terminal event,
// leaving r at the next line, so it can be called repeatedly on the same
// reader; control responses and status lines left over from earlier
// exchanges are skipped. Each call starts with fresh Status de-duplication
// state, so every turn reports its own phases. If the stream ends before the
// terminal event (process died), it returns io.EOF unwrapped and emits no
// terminal event; other read errors are returned as is. It never closes out.
func parseTurn(r *bufio.Reader, out chan<- event.Event) error {
	p := &parser{out: out}
	for {
		l, err := r.ReadString('\n')
		if len(l) > 0 && p.handle(l) {
			return nil
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return io.EOF
			}
			return err
		}
	}
}
