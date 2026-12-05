// Package event defines the backend-neutral events a renderer consumes.
package event

// Event is one of Text, Tool, Denied, Error, Session, Status, Usage or Done.
//
// Turn contract: a backend's Parse emits exactly one terminal event per turn,
// Done on success or Error on failure, after any Denied. The turn ends when
// Parse returns. If the process dies without a result, Parse emits neither
// and the caller treats that as failure.
type Event interface{ isEvent() }

// StatusPhase says what the agent is doing right now.
type StatusPhase int

const (
	// Connecting: the request was sent and nothing came back yet.
	Connecting StatusPhase = iota + 1
	// Thinking: the model is working (no text or tool call in flight).
	Thinking
	// Running: a tool is running; Status.Detail is the tool name.
	Running
	// Answering: reply text is streaming; a live status display ends.
	Answering
)

// Status reports a change of what the agent is doing, for a live status
// line. It renders nothing by itself. Backends may emit Status events
// (optional) and may repeat one; a renderer must cope with none at all.
type Status struct {
	Phase  StatusPhase
	Detail string // tool name for Running; model-originated, untrusted
}

// Text is a streamed fragment of the assistant reply; it may split lines
// and code fences anywhere.
type Text struct{ S string }

// Tool reports that the agent invoked a tool.
type Tool struct{ Name, Summary string }

// Denied lists tools refused in the current mode (headless, no prompts), one
// entry per denial; names may repeat (the renderer de-duplicates and counts).
type Denied struct{ Tools []string }

// ErrKind classifies an Error independently of the backend.
type ErrKind int

const (
	// ErrOther is any failure without a more specific kind (zero value).
	ErrOther ErrKind = iota
	// ErrUnknownSession: the session to resume does not exist.
	ErrUnknownSession
	// ErrNotLoggedIn: the backend CLI is not authenticated. Backends detect
	// this heuristically from message text, so it may be missed.
	ErrNotLoggedIn
	// ErrInterrupted: the turn was cut short because the caller asked the
	// backend to interrupt it (warm processes). Not a failure to alarm the
	// user about; renderers show it dimmed.
	ErrInterrupted
)

// Error is a failure to show the user. It is terminal: no Done follows.
type Error struct {
	Msg  string
	Kind ErrKind
}

// Session reports the backend session id; it renders nothing.
type Session struct{ ID string }

// Usage reports the turn's prompt-cache token counts (from the backend's
// final result, cumulative for the turn). It renders nothing by itself and
// is optional: backends may never emit it.
type Usage struct {
	CacheRead, CacheWrite int
}

// Done marks the successful end of the turn (terminal; no Error follows).
type Done struct{}

func (Text) isEvent()    {}
func (Tool) isEvent()    {}
func (Denied) isEvent()  {}
func (Error) isEvent()   {}
func (Session) isEvent() {}
func (Done) isEvent()    {}
func (Status) isEvent()  {}
func (Usage) isEvent()   {}
