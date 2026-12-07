// The turn side of a background turn: the hidden ask flags and the status
// file a turn keeps while it runs (ADR 0006). The runner itself is unix only
// (ask_turn.go); this part builds everywhere so ask.go does.

package cli

import (
	"strings"
	"sync"
	"time"

	"github.com/vitahoang/cli-agent/internal/render"
	"github.com/vitahoang/cli-agent/internal/turnfile"
)

const defaultTurnWidth = 80

// checkTurnFlags validates the hidden flags and fills in the defaults
// (width 80). It returns a usage message, or "" when they are fine.
func checkTurnFlags(o *askOpts, hasWidth, hasParent bool) string {
	if o.turnDir == "" {
		if hasWidth || o.color != "" || hasParent || o.tty != "" {
			return "--width, --color, --parent and --tty need --turn-dir"
		}
		return ""
	}
	if hasParent && o.parent <= 0 {
		return "--parent must be a positive process id"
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
	// notify is render.notify from the config loaded at the start; "" (no
	// config could be loaded) means off.
	notify string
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
	d  *turnfile.Dir
	id int64 // the turn's id: status.ID while the folder is still ours

	mu    sync.Mutex
	state turnfile.State
	cur   string
	ended bool
	// onReset, when set, is called when the state is set from outside the
	// event stream (waiting, running): the renderer forgets its current step.
	onReset func()
}

// newTurnStatus records the turn's start as a fresh status: this pid, the
// turn id, running, thinking, exit 0 and not detached. Nothing of an earlier
// turn in the folder survives in it. The caller writes it BEFORE replacing
// out, so a poller never sees the old turn's status next to the new turn's
// (empty) output.
func newTurnStatus(d *turnfile.Dir, pid int, id int64, now time.Time) *turnStatus {
	t := &turnStatus{d: d, id: id, state: turnfile.Running, cur: render.StepThinking}
	_, _ = d.Update(func(s *turnfile.Status) {
		*s = turnfile.Status{PID: pid, ID: id, State: t.state, Started: now.Unix(), Step: t.cur}
	})
	return t
}

// turnColor is the colour of a turn: the flag, else on unless NO_COLOR is set.
func turnColor(env Env, flag string) bool {
	switch flag {
	case "on":
		return true
	case "off":
		return false
	}
	return render.ColorEnabled(true, env.Getenv)
}

// peekTurnDir is the value of the last --turn-dir in args (before "--"), or
// "". It lets a turn's status end even when the command line is wrong.
func peekTurnDir(args []string) string { return peekFlag(args, "turn-dir") }

// peekFlag is the value of the last --name in args (before "--"), or "".
func peekFlag(args []string, flagName string) string {
	dir := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		name, val, hasVal := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "-") || name != flagName {
			continue
		}
		if hasVal {
			dir = val
		} else if i+1 < len(args) {
			dir = args[i+1]
			i++
		}
	}
	return dir
}

// turnStatusHook, when set (tests), sees every change of state or step that
// is written.
var turnStatusHook func(turnfile.State, string)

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
	if turnStatusHook != nil {
		turnStatusHook(state, step)
	}
}

// setOutside sets the state from outside the event stream and makes the
// renderer forget its current step, so the two never disagree about it.
func (t *turnStatus) setOutside(state turnfile.State, step string) {
	if t != nil && t.onReset != nil {
		t.onReset()
	}
	t.set(state, step)
}

// waiting: the turn waits for another one (the conversation lock or the
// daemon's queue).
func (t *turnStatus) waiting() { t.setOutside(turnfile.Waiting, render.StepWaiting) }

// running: the turn has the conversation and starts working.
func (t *turnStatus) running() { t.setOutside(turnfile.Running, render.StepThinking) }

// step records the current step (render.Stepper's wording).
func (t *turnStatus) step(step string) { t.set(turnfile.Running, step) }

// end records the exit code; nothing changes the status afterwards. All of
// it happens inside one locked update of the status file:
//   - it checks that the status still belongs to this turn (a newer turn in
//     the same folder is left alone: owned=false, nothing is written or
//     deleted);
//   - tabGone is asked inside the lock too: a turn whose tab went away ends
//     with exit 130 whatever the backend did, and removes out and seen (nobody
//     can read them);
//   - it returns Detached as read there: attach sets it only while the state is
//     not ended, in one update (turnfile.TryDetach), so either end sees it (and
//     the turn notifies) or attach sees the ended state.
func (t *turnStatus) end(exit int, tabGone func() bool) (rc int, detached, lost bool) {
	if t == nil {
		return exit, false, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ended {
		return exit, false, false
	}
	t.ended, t.state, t.cur = true, turnfile.Ended, ""
	rc = exit
	_, _ = t.d.Update(func(s *turnfile.Status) {
		if s.ID != t.id {
			rc = exit
			return
		}
		if lost = tabGone != nil && tabGone(); lost {
			rc = 130
			t.d.RemoveOutAndSeen()
		}
		s.State, s.Step, s.Exit = turnfile.Ended, "", rc
		detached = s.Detached
	})
	if turnStatusHook != nil {
		turnStatusHook(turnfile.Ended, "")
	}
	return rc, detached && !lost, lost
}
