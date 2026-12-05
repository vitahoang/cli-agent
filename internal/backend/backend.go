// Package backend defines the contract between cli-agent and an agent CLI
// (Claude Code, ...) and a registry of the known backends.
package backend

import (
	"context"
	"io"
	"sort"
	"strconv"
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
	// Settings: an absolute path of a settings file the process loads on
	// top of the user's (Claude: --settings). The main session uses it for
	// the per-tab environment hook (spec §12 item 6a). Empty: none.
	Settings string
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
	// ValidSessionID reports whether id is a well-formed session id for
	// this backend. Ids reach command lines, so the daemon refuses others.
	ValidSessionID(id string) bool
}

// InTurnEnv is set to "1" in the environment of every backend process
// cli-agent starts (warm and cold). An `ask` that finds it set runs inside a
// backend turn (a tool call), which holds the conversation lock that ask
// would wait for, forever: it fails at once instead. Being a CLI_AGENT_
// variable it is not part of a warm process's environment fingerprint.
const InTurnEnv = "CLI_AGENT_IN_TURN"

// WithInTurn returns a copy of env ("K=V" entries) with InTurnEnv=1.
func WithInTurn(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if len(kv) > len(InTurnEnv) && kv[:len(InTurnEnv)+1] == InTurnEnv+"=" {
			continue
		}
		out = append(out, kv)
	}
	return append(out, InTurnEnv+"=1")
}

// WarmRequest describes a long-lived session: the fields of Request except
// Prompt, plus the working directory and the environment to run it with.
type WarmRequest struct {
	Request
	Cwd string
	Env []string // "K=V" entries; its PATH locates the backend's binary
}

// TurnRequest is one user turn sent to a warm session.
type TurnRequest struct {
	Prompt string
}

// Warmer is implemented by backends that can keep one session alive across
// turns. Callers type-assert a Backend.
type Warmer interface {
	// Warm starts a session for req and returns without waiting for the
	// backend to initialise. The caller has checked that req.Mode is one of
	// Modes() and that req.SessionID passes ValidSessionID. An error means
	// no session was started.
	Warm(ctx context.Context, req WarmRequest) (WarmSession, error)
}

// WarmSession is one live backend session. It is defined over turns, not
// over a transport: a backend may write lines to a process's stdin and read
// its stdout, or talk HTTP to a local server.
//
// At most one Turn or SetMode runs at a time (the caller serialises them);
// Interrupt, Close, SessionID, PID and Done may be called at any time.
type WarmSession interface {
	// Turn sends one user turn and returns its events. The channel carries
	// the same events as Backend.Parse and is closed right after the turn's
	// terminal event (Done or Error); a turn stopped by Interrupt ends with
	// Error{Kind: event.ErrInterrupted}. If the session dies mid-turn, the
	// channel is closed without a terminal event and Close reports why.
	// Cancelling ctx abandons the turn at once; the backend may have to end
	// the session to do so, and the channel is still closed. The caller
	// must drain the channel. An error means the turn was not sent.
	Turn(ctx context.Context, req TurnRequest) (<-chan event.Event, error)
	// SetMode switches the permission mode and returns once the backend has
	// confirmed it. On any error (refused, not confirmed before ctx ended,
	// the session died) the mode in force is unknown: the caller must not
	// send turns on this session again and should Close it.
	SetMode(ctx context.Context, mode string) error
	// Interrupt asks the running turn to stop. It never blocks. A turn that
	// is being sent reaches the backend before the interrupt does.
	Interrupt() error
	// Kill ends the session at once, without a grace period: a running Turn
	// or SetMode ends as if the session had died. Close must still be
	// called, and reports the exit.
	Kill()
	// Close ends the session and returns once it is gone. A healthy session
	// gets a short grace period to exit on its own. If the session had
	// already died or broken (a failed SetMode, an abandoned turn, a dead
	// process), Close returns an *ExitError saying how it ended.
	Close() error
	// SessionID is the conversation id: the one the session was started
	// with, or the one the backend created for it.
	SessionID() string
	// PID is the id of the session's process, 0 if it has none.
	PID() int
	// Done is closed once the session has ended (by Close or on its own) or
	// was broken (killed, a failed SetMode, a turn stream cut short), in
	// which case Turn fails before sending anything. Close still waits for
	// the process itself.
	Done() <-chan struct{}
}

// ExitError describes how a session's process ended. Its message names the
// status only when it is a failure ("exited with status 3: <stderr>").
type ExitError struct {
	Code   int    // exit status, -1 if unknown or killed by a signal
	Stderr string // tail of its stderr since the last turn started
}

func (e *ExitError) Error() string {
	s := "exited"
	if e.Code > 0 {
		s += " with status " + strconv.Itoa(e.Code)
	}
	if e.Stderr != "" {
		s += ": " + e.Stderr
	}
	return s
}

// Runner is implemented by backends that have no one-shot command: the cold
// path calls Run instead of running Command. The channel carries the same
// events as Parse and is closed when the turn has ended.
type Runner interface {
	Run(ctx context.Context, req Request) (<-chan event.Event, error)
}

// LoginState is what a login check found out.
type LoginState int

const (
	// LoginUnknown: the check could not tell (command failed, odd output).
	LoginUnknown LoginState = iota
	LoggedIn
	LoggedOut
)

// LoginStatus is the outcome of CheckLogin. Detail is one short line and
// never identifies the user: no tokens, emails or organisation names.
type LoginStatus struct {
	State  LoginState
	Detail string
}

// LoginChecker is implemented by backends that can tell, without spending
// quota, whether the user is logged in. Callers type-assert a Backend.
// env is the environment to run the check with ("K=V"; nil means the
// process's own). A non-nil error means the check itself could not run.
type LoginChecker interface {
	CheckLogin(ctx context.Context, env []string) (LoginStatus, error)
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
