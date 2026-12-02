// Package backend defines the contract between cli-agent and an agent CLI
// (Claude Code, ...) and a registry of the known backends.
package backend

import (
	"bufio"
	"io"
	"sort"
	"sync"

	"github.com/vitahoang/cli-agent/internal/event"
)

// Mode is a permission mode a backend understands.
type Mode struct {
	Name      string
	Dangerous bool // needs allow_dangerous_modes
}

// SessionStyle says who picks the conversation id.
type SessionStyle int

const (
	// Preset: cli-agent generates the id and passes it on the first call.
	Preset SessionStyle = iota
	// Reported: the backend invents the id and reports it in its output.
	Reported
)

// Request describes one turn.
type Request struct {
	Prompt    string
	Mode      string
	SessionID string // preset id (new session) or id to resume
	Resume    bool
	Model     string // optional model name; empty means the CLI default
	NoMCP     bool   // do not load MCP servers from user/project config
}

// Invocation is a process to run: Argv[0] is the binary; Stdin, when not
// empty, is written to the process's standard input (the prompt travels here,
// not in argv, because argv is visible to other users via ps).
type Invocation struct {
	Argv  []string
	Stdin string
}

// Backend adapts one agent CLI.
type Backend interface {
	Name() string
	// Binary is the executable looked up on PATH.
	Binary() string
	// Modes lists the supported modes, the default first.
	Modes() []Mode
	SessionStyle() SessionStyle
	// Command builds the process to run for req. It returns an error if
	// req.Mode is not one of Modes() or if req.SessionID is empty (every
	// current backend needs an id for both new and resumed sessions, so
	// Resume with an empty id is rejected too).
	Command(req Request) (Invocation, error)
	// Parse reads the CLI's stdout until EOF and sends events on out.
	//
	// It emits exactly one terminal event per turn: Done on success or Error
	// on failure, after any Denied. The turn ends when Parse returns. If the
	// process dies without a result, Parse emits neither; the caller treats
	// that as failure (e.g. from the exit status). The caller must keep
	// draining out until Parse returns, or Parse blocks. Parse never closes
	// out; the caller owns the channel. Parse may also emit
	// event.Status events (optional, may repeat) to drive a live status
	// line; callers must cope with a backend that emits none. A read error is returned; malformed
	// input is never an error.
	Parse(r io.Reader, out chan<- event.Event) error
	// LoginHint is a one-line command the user runs to authenticate.
	LoginHint() string
	// InstallHint is a one-line instruction to install the CLI.
	InstallHint() string
	// ModeChangeOnResume reports whether a resumed session may use a
	// different mode than the one it started with.
	ModeChangeOnResume() bool
}

// Warmer is implemented by backends that can keep one process alive across
// turns (stream-json on stdin and stdout). Callers type-assert a Backend.
type Warmer interface {
	// WarmCommand builds the long-lived process: like Command, same session
	// and mode rules, but the prompt is not on stdin (Invocation.Stdin is
	// empty); turns are sent later as EncodeTurn lines.
	WarmCommand(req Request) (Invocation, error)
	// EncodeTurn returns one newline-terminated JSON line carrying prompt.
	EncodeTurn(prompt string) []byte
	// EncodeSetMode returns a newline-terminated control request switching
	// the permission mode; it errors if mode is not in Modes().
	EncodeSetMode(mode string, requestID string) ([]byte, error)
	// EncodeInterrupt returns a newline-terminated control request that
	// interrupts the running turn.
	EncodeInterrupt(requestID string) []byte
	// ParseControlResponse inspects one stdout line. isControl reports
	// whether it is a control response at all; requestID is the request it
	// answers, ok whether the request succeeded, errMsg the backend's reason
	// when it did not. A caller that changes the mode must wait for ok on
	// its request id: a refused change leaves the old mode in force.
	ParseControlResponse(line []byte) (requestID string, ok bool, errMsg string, isControl bool)
	// ParseTurn reads exactly one turn from a continuous stream and sends
	// the same events as Parse. It returns right after the turn's terminal
	// event (Done or Error), leaving r at the next line, so it can be called
	// repeatedly on the same reader. Control responses and status lines left
	// over from earlier exchanges are skipped. A turn interrupted via
	// EncodeInterrupt ends with Error{Kind: event.ErrInterrupted}. If the
	// stream ends before the terminal event (process died), it returns
	// io.EOF itself (not wrapped) and emits no terminal event; other read
	// errors are returned as is. Like Parse, it never closes out.
	ParseTurn(r *bufio.Reader, out chan<- event.Event) error
}

var (
	mu       sync.Mutex
	registry = map[string]Backend{}
)

// Register adds b; backend packages call it from init.
func Register(b Backend) {
	mu.Lock()
	defer mu.Unlock()
	registry[b.Name()] = b
}

// Get returns the backend registered under name.
func Get(name string) (Backend, bool) {
	mu.Lock()
	defer mu.Unlock()
	b, ok := registry[name]
	return b, ok
}

// All returns the registered backends sorted by name.
func All() []Backend {
	mu.Lock()
	defer mu.Unlock()
	out := make([]Backend, 0, len(registry))
	for _, b := range registry {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

// Unregister removes the backend registered under name. It exists so tests
// that register fakes can clean up.
func Unregister(name string) {
	mu.Lock()
	defer mu.Unlock()
	delete(registry, name)
}
