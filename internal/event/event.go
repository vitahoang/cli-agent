// Package event defines the backend-neutral events a renderer consumes.
package event

// Event is one of Text, Tool, Denied, Error, Session or Done.
type Event interface{ isEvent() }

// Text is a streamed fragment of the assistant reply; it may split lines
// and code fences anywhere.
type Text struct{ S string }

// Tool reports that the agent invoked a tool.
type Tool struct{ Name, Summary string }

// Denied lists tools refused in the current mode (headless, no prompts).
type Denied struct{ Tools []string }

// Error is a failure to show the user.
type Error struct{ Msg string }

// Session reports the backend session id; it renders nothing.
type Session struct{ ID string }

// Done marks the end of the turn.
type Done struct{}

func (Text) isEvent()    {}
func (Tool) isEvent()    {}
func (Denied) isEvent()  {}
func (Error) isEvent()   {}
func (Session) isEvent() {}
func (Done) isEvent()    {}
