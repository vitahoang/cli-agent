// Package backend defines the contract between cli-agent and an agent CLI
// (Claude Code, ...) and a registry of the known backends.
package backend

import (
	"io"
	"sort"
	"sync"

	"github.com/cli-agent/cli-agent/internal/event"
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
}

// Backend adapts one agent CLI.
type Backend interface {
	Name() string
	// Binary is the executable looked up on PATH.
	Binary() string
	// Modes lists the supported modes, the default first.
	Modes() []Mode
	SessionStyle() SessionStyle
	// Command returns the full argv, with the binary name as argv[0].
	Command(req Request) []string
	// Parse reads the CLI's stdout until EOF and sends events on out.
	// It never closes out; the caller owns the channel. A read error is
	// returned; malformed input is never an error.
	Parse(r io.Reader, out chan<- event.Event) error
	// ModeChangeOnResume reports whether a resumed session may use a
	// different mode than the one it started with.
	ModeChangeOnResume() bool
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
