package render

import (
	"strings"

	"github.com/vitahoang/cli-agent/internal/event"
)

// Step names: what the agent is doing right now, in words. The in-stream
// status line, a background turn's status file and the shell's status line
// all take their wording and their cuts from here (spec 2026-12-07 §7.17).
const (
	StepThinking = "thinking"
	StepWriting  = "writing reply"
	// StepWaiting is shown by a turn that waits for another tab's turn. It
	// does not come from an event: the process running the turn knows.
	StepWaiting = "waiting for another tab"
)

const (
	maxToolName = maxStatusDetail // runes of a tool name
	maxToolArg  = 80              // runes of the whole label without a width

	// StatusPrefixWidth is the width of what the shell's status line shows
	// before the step, "⠼ agent · mm:ss · ". It is the one place that number
	// lives: a step is cut to the terminal width minus it.
	StatusPrefixWidth = 18
	minStepWidth      = 8
)

// Cut makes s one sanitised line (control sequences stripped, runs of
// whitespace collapsed) of at most max runes, ending in "…" when it was cut.
// The in-stream status line cuts a tool name with it, as does ToolStep.
func Cut(s string, max int) string {
	s = oneLine(s)
	if rs := []rune(s); len(rs) > max {
		return string(rs[:max-1]) + "…"
	}
	return s
}

// ToolStep is the step of a tool call: "<Tool>" or "<Tool>: <short arg>".
// The tool name is cut like the in-stream status cuts it; the whole label is
// cut to what a terminal of width columns leaves after the status line's
// prefix (StatusPrefixWidth), at least minStepWidth runes, never wrapped. A
// width <= 0 means maxToolArg runes.
func ToolStep(name, arg string, width int) string {
	label := Cut(name, maxToolName)
	if arg = oneLine(arg); arg != "" {
		label += ": " + arg
	}
	limit := maxToolArg
	if width > 0 {
		limit = max(width-StatusPrefixWidth, minStepWidth)
	}
	return Cut(label, limit)
}

// Stepper turns the events of a turn into its current step. The zero value
// is ready to use; it is not safe for concurrent use.
type Stepper struct {
	// Width, when positive, is the terminal width a step is cut to fit
	// (after StatusPrefixWidth).
	Width int
	cur   string
}

// Reset forgets the current step, so the next one is reported even when it
// equals it. A caller that overrides the step from outside (a turn that
// starts waiting, or running again) calls it to keep its copy and this one in
// step.
func (s *Stepper) Reset() { s.cur = "" }

// Observe takes one event and returns the new step and true when the step
// changed.
func (s *Stepper) Observe(e event.Event) (string, bool) {
	var step string
	switch e := e.(type) {
	case event.Status:
		switch e.Phase {
		case event.Connecting, event.Thinking:
			step = StepThinking
		case event.Running:
			step = ToolStep(e.Detail, "", s.Width)
		case event.Answering:
			step = StepWriting
		}
	case event.Tool:
		step = ToolStep(e.Name, e.Summary, s.Width)
	case event.Text:
		// a backend that sends no Status events
		step = StepWriting
	}
	if step == "" || strings.TrimSpace(step) == "" || step == s.cur {
		return "", false
	}
	s.cur = step
	return step, true
}
