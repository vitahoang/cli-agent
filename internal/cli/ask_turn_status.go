// The turn side of a background turn: the hidden ask flags and the status
// file a turn keeps while it runs (ADR 0006). The runner itself is unix only
// (ask_turn.go); this part builds everywhere so ask.go does.

package cli

import (
	"sync"
	"time"

	"github.com/vitahoang/cli-agent/internal/render"
	"github.com/vitahoang/cli-agent/internal/turnfile"
)

const defaultTurnWidth = 80

// checkTurnFlags validates the hidden flags and fills in the defaults
// (width 80). It returns a usage message, or "" when they are fine.
func checkTurnFlags(o *askOpts, hasWidth bool) string {
	if o.turnDir == "" {
		if hasWidth || o.color != "" {
			return "--width and --color need --turn-dir"
		}
		return ""
	}
	if !turnSupported {
		return "--turn-dir is not supported on this platform"
	}
	switch {
	case !hasWidth:
		o.width = defaultTurnWidth
	case o.width <= 0:
		return "--width must be a positive number"
	}
	switch o.color {
	case "", "on", "off":
	default:
		return `--color must be "on" or "off"`
	}
	return ""
}

// turnRun is what runAskTurn needs to know while it renders into a folder.
type turnRun struct {
	status *turnStatus
	color  bool
	width  int
}

// statusOrNil is the status file, nil-safe on a nil turnRun (a foreground ask).
func (t *turnRun) statusOrNil() *turnStatus {
	if t == nil {
		return nil
	}
	return t.status
}

// turnStatus keeps status.json current. Its methods do nothing on a nil
// receiver, so the foreground ask needs no checks. Write errors are ignored:
// a status file that cannot be written must not fail the turn.
type turnStatus struct {
	d *turnfile.Dir

	mu    sync.Mutex
	state turnfile.State
	cur   string
	ended bool
}

// newTurnStatus records the turn's start: running, thinking. Detached is left
// as it is: attach may have set it already.
func newTurnStatus(d *turnfile.Dir, pid int, now time.Time) *turnStatus {
	t := &turnStatus{d: d, state: turnfile.Running, cur: render.StepThinking}
	_, _ = d.Update(func(s *turnfile.Status) {
		s.PID, s.State, s.Started, s.Step, s.Exit = pid, t.state, now.Unix(), t.cur, 0
	})
	return t
}

func (t *turnStatus) set(state turnfile.State, step string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ended || (state == t.state && step == t.cur) {
		return
	}
	t.state, t.cur = state, step
	_, _ = t.d.Update(func(s *turnfile.Status) { s.State, s.Step = state, step })
}

// waiting: the turn waits for another one (the conversation lock or the
// daemon's queue).
func (t *turnStatus) waiting() { t.set(turnfile.Waiting, render.StepWaiting) }

// running: the turn has the conversation and starts working.
func (t *turnStatus) running() { t.set(turnfile.Running, render.StepThinking) }

// step records the current step (render.Stepper's wording).
func (t *turnStatus) step(step string) { t.set(turnfile.Running, step) }

// end records the exit code; nothing changes the status afterwards.
func (t *turnStatus) end(exit int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ended {
		return
	}
	t.ended, t.state, t.cur = true, turnfile.Ended, ""
	_, _ = t.d.Update(func(s *turnfile.Status) { s.State, s.Step, s.Exit = turnfile.Ended, "", exit })
}
