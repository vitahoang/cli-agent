// Package daemon keeps warm backend processes (one per conversation) behind a
// per-user unix socket, so only the first message of a conversation pays the
// backend's start-up cost (spec §11).
//
// Protocol: newline-delimited JSON. A client connects, writes exactly one
// Request line and reads Frame lines until an End frame; then the connection
// is closed. One request per connection.
//
//	client → daemon (every request carries "v":1):
//	  {"v":1,"op":"warm","key":…,"backend":…,"mode":…,"session_id":…,"resume":bool,"cwd":…,"model":…,"no_mcp":bool}
//	  {"v":1,"op":"ask", …same fields…, "prompt":…}
//	  {"v":1,"op":"interrupt","key":…}
//	  {"v":1,"op":"status"}
//	  {"v":1,"op":"stop"}
//	daemon → client:
//	  {"event":{"kind":"text","text":…}}
//	  {"event":{"kind":"tool","name":…,"summary":…}}
//	  {"event":{"kind":"status","phase":"connecting|thinking|running|answering","detail":…}}
//	  {"event":{"kind":"denied","tools":[…]}}
//	  {"event":{"kind":"error","msg":…,"error_kind":"other|unknown_session|not_logged_in|interrupted"}}
//	  {"event":{"kind":"session","id":…}}
//	  {"event":{"kind":"done"}}
//	  {"status":{"processes":[{"key":…,"backend":…,"mode":…,"session_id":…,"idle_seconds":N,"busy":bool,"pid":N}]}}
//	  {"end":{"ok":bool,"session_id":…,"reason":…}}   (always last, exactly once)
//
// A request with another "v" gets {"end":{"ok":false,"reason":"version","v":1}}
// so a newer client can stop and replace an old daemon.
package daemon

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/vitahoang/cli-agent/internal/event"
)

// Version is the protocol version carried in every request.
const Version = 1

// Request operations.
const (
	OpWarm      = "warm"
	OpAsk       = "ask"
	OpInterrupt = "interrupt"
	OpStatus    = "status"
	OpStop      = "stop"
)

// End reasons (End.Reason) for ok=false. ReasonExited and ReasonBadRequest
// are prefixes; details follow after ": ".
const (
	ReasonBusy           = "busy"                        // a turn is already running on this conversation
	ReasonNotWarmable    = "not_warmable"                // the backend has no warm protocol
	ReasonUnknownSession = "unknown_session"             // the resumed session does not exist; process dropped
	ReasonExited         = "backend exited"              // the warm process died mid-turn; dropped
	ReasonKilled         = "interrupted: backend killed" // interrupt not honoured in time; dropped
	ReasonVersion        = "version"                     // protocol version mismatch (End.V says ours)
	ReasonBadRequest     = "bad_request"
	ReasonSpawn          = "spawn failed"
	ReasonForbidden      = "forbidden"     // peer is another user
	ReasonShuttingDown   = "shutting_down" // daemon is exiting
	ReasonNotRunning     = "not_running"   // interrupt: no turn in flight (ok=true)
)

// MaxRequestBytes bounds one request line (prompt plus terminal context).
const MaxRequestBytes = 16 << 20

// Request is one client request.
type Request struct {
	V         int    `json:"v"`
	Op        string `json:"op"`
	Key       string `json:"key,omitempty"`
	Backend   string `json:"backend,omitempty"`
	Mode      string `json:"mode,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Resume    bool   `json:"resume,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	Model     string `json:"model,omitempty"`
	NoMCP     bool   `json:"no_mcp,omitempty"`
	Prompt    string `json:"prompt,omitempty"`
}

// Frame is one daemon → client line; exactly one field is set.
type Frame struct {
	Event  *EventFrame  `json:"event,omitempty"`
	Status *StatusReply `json:"status,omitempty"`
	End    *End         `json:"end,omitempty"`
}

// End terminates a reply. For ask, OK means the turn reached its terminal
// event (Done or Error), which was streamed before End; the client derives
// its exit status from that event as the cold path does. OK=false means the
// daemon could not run the turn to completion; Reason says why.
type End struct {
	OK        bool   `json:"ok"`
	SessionID string `json:"session_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
	V         int    `json:"v,omitempty"` // set with ReasonVersion
}

// StatusReply lists the warm processes.
type StatusReply struct {
	Processes []ProcInfo `json:"processes"`
}

// ProcInfo describes one warm process.
type ProcInfo struct {
	Key         string `json:"key"`
	Backend     string `json:"backend"`
	Mode        string `json:"mode"`
	SessionID   string `json:"session_id"`
	IdleSeconds int    `json:"idle_seconds"`
	Busy        bool   `json:"busy"`
	PID         int    `json:"pid"`
}

// EventFrame is the wire form of an event.Event.
type EventFrame struct {
	Kind    string   `json:"kind"`
	Text    string   `json:"text,omitempty"`
	Name    string   `json:"name,omitempty"`
	Summary string   `json:"summary,omitempty"`
	Phase   string   `json:"phase,omitempty"`
	Detail  string   `json:"detail,omitempty"`
	Tools   []string `json:"tools,omitempty"`
	Msg     string   `json:"msg,omitempty"`
	ErrKind string   `json:"error_kind,omitempty"`
	ID      string   `json:"id,omitempty"`
}

var phaseNames = map[event.StatusPhase]string{
	event.Connecting: "connecting",
	event.Thinking:   "thinking",
	event.Running:    "running",
	event.Answering:  "answering",
}

var errKindNames = map[event.ErrKind]string{
	event.ErrOther:          "other",
	event.ErrUnknownSession: "unknown_session",
	event.ErrNotLoggedIn:    "not_logged_in",
	event.ErrInterrupted:    "interrupted",
}

func lookup[K comparable](m map[K]string, name string) (K, bool) {
	for k, v := range m {
		if v == name {
			return k, true
		}
	}
	var zero K
	return zero, false
}

// EncodeEvent returns the wire form of e (nil for an unknown event type).
func EncodeEvent(e event.Event) *EventFrame {
	switch e := e.(type) {
	case event.Text:
		return &EventFrame{Kind: "text", Text: e.S}
	case event.Tool:
		return &EventFrame{Kind: "tool", Name: e.Name, Summary: e.Summary}
	case event.Status:
		return &EventFrame{Kind: "status", Phase: phaseNames[e.Phase], Detail: e.Detail}
	case event.Denied:
		return &EventFrame{Kind: "denied", Tools: e.Tools}
	case event.Error:
		return &EventFrame{Kind: "error", Msg: e.Msg, ErrKind: errKindNames[e.Kind]}
	case event.Session:
		return &EventFrame{Kind: "session", ID: e.ID}
	case event.Done:
		return &EventFrame{Kind: "done"}
	}
	return nil
}

// DecodeEvent turns a wire frame back into an event.
func DecodeEvent(f EventFrame) (event.Event, error) {
	switch f.Kind {
	case "text":
		return event.Text{S: f.Text}, nil
	case "tool":
		return event.Tool{Name: f.Name, Summary: f.Summary}, nil
	case "status":
		p, ok := lookup(phaseNames, f.Phase)
		if !ok {
			return nil, fmt.Errorf("daemon: unknown status phase %q", f.Phase)
		}
		return event.Status{Phase: p, Detail: f.Detail}, nil
	case "denied":
		return event.Denied{Tools: f.Tools}, nil
	case "error":
		k := event.ErrOther
		if f.ErrKind != "" {
			var ok bool
			if k, ok = lookup(errKindNames, f.ErrKind); !ok {
				return nil, fmt.Errorf("daemon: unknown error kind %q", f.ErrKind)
			}
		}
		return event.Error{Msg: f.Msg, Kind: k}, nil
	case "session":
		return event.Session{ID: f.ID}, nil
	case "done":
		return event.Done{}, nil
	}
	return nil, fmt.Errorf("daemon: unknown event kind %q", f.Kind)
}

func writeLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// readLine reads one complete line of at most max bytes.
func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > max {
			return nil, errors.New("daemon: line too long")
		}
		switch {
		case err == nil:
			return line, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(line) > 0:
			return nil, io.ErrUnexpectedEOF
		default:
			return nil, err
		}
	}
}

// WriteRequest writes req as one line.
func WriteRequest(w io.Writer, req Request) error { return writeLine(w, req) }

// ReadRequest reads one request line.
func ReadRequest(r *bufio.Reader) (Request, error) {
	var req Request
	b, err := readLine(r, MaxRequestBytes)
	if err != nil {
		return req, err
	}
	if err := json.Unmarshal(b, &req); err != nil {
		return req, fmt.Errorf("daemon: bad request: %w", err)
	}
	return req, nil
}

// WriteFrame writes f as one line.
func WriteFrame(w io.Writer, f Frame) error { return writeLine(w, f) }

// ReadFrame reads one frame line.
func ReadFrame(r *bufio.Reader) (Frame, error) {
	var f Frame
	b, err := readLine(r, MaxRequestBytes)
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("daemon: bad frame: %w", err)
	}
	return f, nil
}
