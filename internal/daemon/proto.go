// Package daemon keeps warm backend processes (one per conversation) behind a
// per-user unix socket, so only the first message of a conversation pays the
// backend's start-up cost (spec §11).
//
// Protocol: newline-delimited JSON. A client connects, writes exactly one
// Request line and reads Frame lines until an End frame; then the connection
// is closed. One request per connection.
//
//	client → daemon (every request carries "v":3):
//	  {"v":3,"op":"warm","key":…,"backend":…,"mode":…,"session_id":…,"resume":bool,"cwd":…,"model":…,"no_mcp":bool,"env":[…],"settings":…}
//	  {"v":3,"op":"ask", …same fields…, "prompt":…}
//	  {"v":3,"op":"interrupt","key":…,"turn":N}   (turn optional: 0/absent = whichever runs)
//	  {"v":3,"op":"drop","key":…}
//	  {"v":3,"op":"status"}
//	  {"v":3,"op":"stop"}
//	  {"v":N,"op":"upgrade"}   (accepted whatever N: drain in place, then exit)
//	daemon → client:
//	  {"queued":true}     (ask only, first frame when another turn of the conversation runs or waits)
//	  {"accepted":true,"turn":N}   (ask only: its turn starts, the slot is reserved; first frame unless queued)
//	  {"sent":true}       (ask only: the user turn is being written to the backend now)
//	  {"event":{"kind":"text","text":…}}
//	  {"event":{"kind":"tool","name":…,"summary":…}}
//	  {"event":{"kind":"status","phase":"connecting|thinking|running|answering","detail":…}}
//	  {"event":{"kind":"denied","tools":[…]}}
//	  {"event":{"kind":"error","msg":…,"error_kind":"other|unknown_session|not_logged_in|interrupted"}}
//	  {"event":{"kind":"session","id":…}}
//	  {"event":{"kind":"usage","cache_read":N,"cache_write":N}}
//	  {"event":{"kind":"done"}}
//	  {"status":{"processes":[{"key":…,"backend":…,"mode":…,"session_id":…,"idle_seconds":N,"busy":bool,"queued":N,"pid":N}],
//	             "build":{"version":…,"exe":…,"mtime":…,"pid":N},"draining":bool}}
//	  {"end":{"ok":bool,"session_id":…,"reason":…}}   (always last, once)
//
// End is missing only when a frame write to the client failed (it stopped
// reading for WriteTimeout, 60 s): the daemon then interrupts the turn and
// closes the connection, and the client sees EOF.
//
// warm/ask: "session_id" must be an id the backend accepts (Claude: a UUID),
// "mode" one of its modes, and "model" must not start with "-"
// (else bad_request). The mode is applied by ask only (warm never changes a
// live process's mode).
//
// "env" is the client's full environment ("K=V" entries, as os.Environ). A
// process is spawned with it (and its PATH locates the backend binary); a
// later request whose env differs replaces an idle process. Absent, the
// daemon's own environment is used. env is never logged nor reported by
// status. "settings" (optional, absolute path) is a settings file the
// process loads (Claude: --settings) holding the per-tab environment hook;
// with it, env is not part of what replaces a process (main session).
//
// Turns of one conversation (key) run one at a time, in arrival order
// (protocol v3; v2 answered a second ask "busy"). cli-agent's own ask also
// holds the conversation's file lock for the whole ask, so for it this queue
// is a safety net. An ask that has to wait
// gets {"queued":true} at once and {"accepted":true} when its turn starts;
// one that does not gets "accepted" at once. "accepted" is sent before any
// backend start-up, so a client applies a short liveness timeout to the
// first frame only (queued or accepted), none while queued, and none to the
// turn. A queued client that closes its connection just leaves the queue;
// the running turn is not touched. If the conversation's process ends while
// asks wait, the next one starts a new process. "accepted" carries the
// turn's id; an interrupt op naming it acts on that turn only, so a late
// interrupt never reaches the next queued turn.
//
// "sent" is sent immediately before the user turn is written to the backend
// (after any mode change was verified, and after re-checking that the client
// is still there and has not interrupted). Before it nothing reached the
// backend, so a client may run the turn elsewhere (cold) if the exchange
// fails; after it the turn may be running, so a failure (EOF, any ok=false
// End) is a crash and the turn must not be sent again. The exceptions are
// ends the backend itself reported as "this turn did nothing":
// unknown_session (the resumed session does not exist). Protocol v2
// introduced it: a v1 daemon never sends it, and a client could not tell
// "not sent" from "old daemon".
// status, warm, drop, interrupt and stop answer at once even while a turn
// is running. warm changes nothing while a turn of the conversation runs or
// waits and answers {"ok":true,"reason":"busy"} (each queued ask replaces the
// idle process itself if it differs).
//
// A request with another "v" gets {"end":{"ok":false,"reason":"version","v":3}},
// except upgrade, which is accepted whatever its "v".
//
// Upgrades (spec 2026-12-04 §12.7–9). status reports the daemon's build:
// main.version, its executable's path and modification time. A client
// whose own build should replace it (NeedsUpgrade, or an older protocol)
// sends upgrade; the daemon answers ok and drains in place: it keeps its
// socket and lock, starts no turn (warm answers "upgrading"; an ask, even
// one already queued, gets {"queued":true} and is held), lets the running
// turns finish (interrupt and status still work), stops its idle
// processes, then closes its listener, waits for its processes to end,
// answers the held asks {"end":{"ok":false,"reason":"upgrading"}} (nothing
// was sent) and exits. The client then starts a new daemon and sends the
// ask again. So nothing runs in two daemons at once. A drain lasting
// DrainTimeout (10 min) kills the turns left: their connections are closed
// without an End frame. A daemon without the op (protocol v2 answers with
// its version error) is sent stop, once. A client never replaces a daemon
// of a newer protocol (it runs cold).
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
const Version = 3

// Request operations.
const (
	OpWarm      = "warm"
	OpAsk       = "ask"
	OpInterrupt = "interrupt"
	OpStatus    = "status"
	OpStop      = "stop"
	// OpDrop stops and forgets key's process if it is idle (a turn runs or
	// waits: ReasonBusy; no process: ok with ReasonNotRunning).
	OpDrop = "drop"
	// OpUpgrade makes the daemon drain in place and exit (see the package
	// doc). It is the one op accepted whatever the request's "v".
	OpUpgrade = "upgrade"
)

// End reasons (End.Reason) for ok=false. ReasonExited and ReasonBadRequest
// are prefixes; details follow after ": ".
const (
	ReasonBusy           = "busy"                        // drop (ok=false), warm (ok=true): a turn runs or waits on this conversation
	ReasonNotWarmable    = "not_warmable"                // the backend has no warm protocol
	ReasonUnknownSession = "unknown_session"             // the resumed session does not exist; process dropped
	ReasonExited         = "backend exited"              // the warm process died mid-turn; dropped
	ReasonKilled         = "interrupted: backend killed" // interrupt not honoured in time; dropped
	ReasonVersion        = "version"                     // protocol version mismatch (End.V says ours)
	ReasonBadRequest     = "bad_request"
	ReasonSpawn          = "spawn failed"
	ReasonForbidden      = "forbidden"     // peer is another user
	ReasonShuttingDown   = "shutting_down" // daemon is exiting
	ReasonNotRunning     = "not_running"   // interrupt/drop: nothing to act on (ok=true)
	// ReasonModeChangeFailed: the backend refused (or did not confirm) a
	// permission-mode change and a process with the requested mode could
	// not be started; details follow after ": ". The turn was not sent.
	ReasonModeChangeFailed = "mode_change_failed"
	ReasonInternal         = "internal" // a daemon bug (recovered panic)
	// ReasonUpgrading: the daemon drained for an upgrade and is exiting;
	// nothing was started (ask, warm). The client waits for its successor
	// and sends the request again.
	ReasonUpgrading = "upgrading"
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
	// Turn (interrupt): the turn to interrupt, from its accepted frame;
	// 0 means whichever runs.
	Turn uint64 `json:"turn,omitempty"`
	// Env is the client's environment (see the package doc). Never logged.
	Env []string `json:"env,omitempty"`
	// Settings (warm/ask, optional): the absolute path of the settings
	// file with the per-tab environment hook (main session, spec §12 6a).
	// Set, the environment is left out of the process's fingerprint: one
	// process serves every tab, and its commands take the sending tab's
	// environment from the hook. The path is part of the fingerprint.
	Settings string `json:"settings,omitempty"`
}

// Frame is one daemon → client line; exactly one field is set
// (Queued, Accepted and Sent count when true; Turn goes with Accepted).
type Frame struct {
	Queued   bool         `json:"queued,omitempty"`
	Accepted bool         `json:"accepted,omitempty"`
	Turn     uint64       `json:"turn,omitempty"`
	Sent     bool         `json:"sent,omitempty"`
	Event    *EventFrame  `json:"event,omitempty"`
	Status   *StatusReply `json:"status,omitempty"`
	End      *End         `json:"end,omitempty"`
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

// StatusReply lists the warm processes and says which build the daemon is.
type StatusReply struct {
	Processes []ProcInfo `json:"processes"`
	Build     *Build     `json:"build,omitempty"`    // absent from daemons older than the upgrade op
	Draining  bool       `json:"draining,omitempty"` // an upgrade's drain is in progress
}

// ProcInfo describes one warm process.
type ProcInfo struct {
	Key         string `json:"key"`
	Backend     string `json:"backend"`
	Mode        string `json:"mode"`
	SessionID   string `json:"session_id"`
	IdleSeconds int    `json:"idle_seconds"`
	Busy        bool   `json:"busy"`
	Queued      int    `json:"queued,omitempty"` // asks waiting for the running turn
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
	// usage
	CacheRead  int `json:"cache_read,omitempty"`
	CacheWrite int `json:"cache_write,omitempty"`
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

// EncodeEvent returns the wire form of e. An unknown event type gives
// (nil, nil): there is nothing to send. An unknown status phase or error
// kind is an error rather than a frame DecodeEvent would reject.
func EncodeEvent(e event.Event) (*EventFrame, error) {
	switch e := e.(type) {
	case event.Text:
		return &EventFrame{Kind: "text", Text: e.S}, nil
	case event.Tool:
		return &EventFrame{Kind: "tool", Name: e.Name, Summary: e.Summary}, nil
	case event.Status:
		name, ok := phaseNames[e.Phase]
		if !ok {
			return nil, fmt.Errorf("daemon: unknown status phase %d", e.Phase)
		}
		return &EventFrame{Kind: "status", Phase: name, Detail: e.Detail}, nil
	case event.Denied:
		return &EventFrame{Kind: "denied", Tools: e.Tools}, nil
	case event.Error:
		name, ok := errKindNames[e.Kind]
		if !ok {
			return nil, fmt.Errorf("daemon: unknown error kind %d", e.Kind)
		}
		return &EventFrame{Kind: "error", Msg: e.Msg, ErrKind: name}, nil
	case event.Session:
		return &EventFrame{Kind: "session", ID: e.ID}, nil
	case event.Usage:
		return &EventFrame{Kind: "usage", CacheRead: e.CacheRead, CacheWrite: e.CacheWrite}, nil
	case event.Done:
		return &EventFrame{Kind: "done"}, nil
	}
	return nil, nil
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
	case "usage":
		return event.Usage{CacheRead: f.CacheRead, CacheWrite: f.CacheWrite}, nil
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
