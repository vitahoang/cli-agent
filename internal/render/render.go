// Package render turns events into terminal output.
package render

import (
	"bytes"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vitahoang/cli-agent/internal/event"
)

const (
	ansiDim    = "\x1b[2m"
	ansiYellow = "\x1b[33m"
	ansiRed    = "\x1b[31m"
	ansiReset  = "\x1b[0m"
	// ansiOrange is 256-colour 208, the prompt marker colour.
	ansiOrange = "\x1b[38;5;208m"
	// clearLine returns to column 0 and erases the line.
	clearLine = "\r\x1b[2K"

	maxStatusDetail = 40 // runes of a tool name shown in the status line

	maxSummary = 120 // runes, including the trailing "…"
	maxIndent  = 8   // leading spaces/tabs held back before a fence marker
	maxHold    = 4096
)

// spinnerFrames are the status line's animation frames, one per Tick/draw.
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Options configure a Renderer.
type Options struct {
	Color bool
	// Status enables the live status line (event.Status + Tick). It needs
	// Color as well; without both, Status events and Tick do nothing.
	Status bool
	// Now is the clock for the status line's elapsed time. Nil means time.Now.
	Now func() time.Time
	// TTY is true when the output is a terminal (colour may still be off
	// because of NO_COLOR). The cold-cache note needs it.
	TTY bool
	// ColdCacheNote is the cache-write token threshold of the cold-cache
	// note; 0 turns it off. See the note in Handle's event.Done case.
	ColdCacheNote int
	// OnStep, when set, is called with the turn's current step (see Stepper)
	// each time it changes. It works without the live status line: a turn
	// rendered to a file reports its step this way.
	OnStep func(step string)
	// Width, when positive, is the terminal width a step is cut to fit (see
	// Stepper).
	Width int
}

// coldCacheNote is printed after a reply that had to build the prompt cache.
const coldCacheNote = "(cold cache: this reply built the prompt cache, so it was slower)"

// ColorEnabled reports whether ANSI colour should be used: the output must be
// a TTY and NO_COLOR must be unset or empty (https://no-color.org).
func ColorEnabled(isTTY bool, getenv func(string) string) bool {
	return isTTY && getenv("NO_COLOR") == ""
}

// Renderer writes events to w. It is not safe for concurrent use.
//
// All model-originated strings are stripped of terminal control sequences
// before output; only the renderer's own colour codes reach the terminal.
type Renderer struct {
	w     io.Writer
	color bool
	san   sanitizer // state for the streamed Text events

	inFence  bool // between an opening and closing fence line
	fenceCh  byte // '`' or '~' of the open fence
	fenceLen int  // length of the opening marker run
	atBOL    bool // no byte of the current line has been emitted yet
	// pend holds the start of the current line while it could still be a
	// fence line: up to maxIndent spaces/tabs, then a run of one marker char.
	pend    []byte
	nmark   int  // length of the marker run in pend
	mch     byte // marker char of that run
	holding bool // run reached 3: hold the whole line until its newline
	lineDim bool // current line was opened with the dim code

	// live status line (see Handle for event.Status, Tick)
	statusOn bool // Options.Status && Options.Color
	now      func() time.Time
	active   bool // a status is current (it may not be drawn, e.g. mid-line)
	phase    event.StatusPhase
	detail   string // sanitized
	since    time.Time
	drawn    bool // the status line is currently on screen, cursor right after it
	frame    int

	// cold-cache note: shown only on a TTY, for a turn whose cache writes
	// exceed both the threshold and the cache reads.
	coldAt int // threshold; 0 = off, also forced to 0 off a TTY
	usage  *event.Usage

	// step reporting (Options.OnStep)
	stepper Stepper
	onStep  func(string)
}

// New returns a Renderer writing to w.
func New(w io.Writer, o Options) *Renderer {
	now := o.Now
	if now == nil {
		now = time.Now
	}
	r := &Renderer{w: w, color: o.Color, atBOL: true, statusOn: o.Status && o.Color, now: now,
		stepper: Stepper{Width: o.Width}, onStep: o.OnStep}
	if o.TTY && o.ColdCacheNote > 0 {
		r.coldAt = o.ColdCacheNote
	}
	return r
}

// Tick redraws the status line, advancing the spinner, if a status is current
// and the cursor is at column 0. Call it about every 80ms; it does nothing
// when the status line is disabled.
func (r *Renderer) Tick(now time.Time) {
	var b bytes.Buffer
	r.drawStatus(&b, now)
	if b.Len() > 0 {
		_, _ = r.w.Write(b.Bytes())
	}
}

// drawStatus writes the status line (replacing the drawn one) to b.
func (r *Renderer) drawStatus(b *bytes.Buffer, now time.Time) {
	if !r.statusOn || !r.active || !r.atBOL || len(r.pend) > 0 {
		return
	}
	secs := int(now.Sub(r.since) / time.Second)
	if secs < 0 {
		secs = 0
	}
	var text string
	switch r.phase {
	case event.Connecting:
		text = "connecting…"
	case event.Thinking:
		text = "thinking…"
	case event.Running:
		text = "running " + r.detail + "…"
		if r.detail == "" {
			text = "running…"
		}
	default:
		return
	}
	b.WriteString(StatusLine(r.frame, text, secs))
	r.frame++
	r.drawn = true
}

// StatusLine is the in-stream status line for animation frame frame (any
// number: it wraps) and text from StatusWording or the renderer's own
// wording, with secs elapsed: the clear-line prefix, the orange spinner, the
// dim text and seconds. Tick draws exactly this, so `attach` (which draws the
// status of a turn it watches from a file) cannot drift from the foreground.
func StatusLine(frame int, text string, secs int) string {
	if frame < 0 {
		frame = 0
	}
	return clearLine + ansiOrange + spinnerFrames[frame%len(spinnerFrames)] + ansiReset +
		" " + ansiDim + text + " " + strconv.Itoa(secs) + "s" + ansiReset
}

// ClearStatus is what erases a drawn status line.
const ClearStatus = clearLine

// StatusWording is the in-stream status text for a turn that is waiting (for
// another tab) or running with the given step (see Stepper); step "" is a
// turn that has not reported one yet, which the foreground shows as
// connecting. ok is false when no status is shown: once the reply is being
// written the renderer clears its line.
func StatusWording(waiting bool, step string) (text string, ok bool) {
	switch {
	case waiting:
		return StepWaiting + "…", true
	case step == "":
		return "connecting…", true
	case step == StepThinking:
		return "thinking…", true
	case step == StepWriting:
		return "", false
	}
	name, _, _ := strings.Cut(step, ": ")
	return "running " + name + "…", true
}

// setStatus handles an event.Status.
func (r *Renderer) setStatus(b *bytes.Buffer, s event.Status) {
	if !r.statusOn {
		return
	}
	if s.Phase == event.Answering {
		r.active = false
		return // Handle has already cleared the line
	}
	detail := Cut(s.Detail, maxStatusDetail)
	if !r.active || s.Phase != r.phase || detail != r.detail {
		r.since = r.now()
	}
	r.active, r.phase, r.detail = true, s.Phase, detail
	r.drawStatus(b, r.now())
}

// clearStatus erases the drawn status line, if any.
func (r *Renderer) clearStatus(b *bytes.Buffer) {
	if r.drawn {
		b.WriteString(clearLine)
		r.drawn = false
	}
}

// Handle renders one event.
//
// Output that is not an event.Status first erases the status line, so it
// never goes stale; an event.Answering status erases it at once.
func (r *Renderer) Handle(e event.Event) {
	if r.onStep != nil {
		if step, ok := r.stepper.Observe(e); ok {
			r.onStep(step)
		}
	}
	var b bytes.Buffer
	terminal := false // ends the status line even if it prints nothing
	switch e := e.(type) {
	case event.Status:
		if e.Phase == event.Answering {
			r.clearStatus(&b)
		}
		r.setStatus(&b, e)
	case event.Text:
		r.text(&b, r.san.filter(e.S))
	case event.Tool:
		r.breakLine(&b)
		r.styled(&b, ansiDim, "  ⚙ "+strings.TrimSpace(oneLine(e.Name)+" "+truncate(oneLine(e.Summary)))+"\n")
	case event.Denied:
		if len(e.Tools) == 0 {
			return
		}
		r.breakLine(&b)
		clean := make([]string, len(e.Tools))
		for i, t := range e.Tools {
			clean[i] = oneLine(t)
		}
		// The count is the number of denied actions (a tool denied twice
		// counts twice); the parenthesised list is the unique tool names.
		r.styled(&b, ansiYellow, fmt.Sprintf("⚠ %d action(s) denied in this mode (%s) — Shift+Tab to change mode\n",
			len(e.Tools), strings.Join(uniqueSorted(clean), ", ")))
	case event.Error:
		terminal = true
		r.usage = nil
		r.breakLine(&b)
		if e.Kind == event.ErrInterrupted {
			r.styled(&b, ansiDim, "⏹ interrupted\n")
			break
		}
		r.styled(&b, ansiRed, "✗ "+strings.TrimRight(clean(e.Msg), "\r\n")+"\n")
	case event.Usage:
		if r.coldAt > 0 {
			u := e
			r.usage = &u
		}
	case event.Done:
		terminal = true
		r.finish(&b)
		if u := r.usage; u != nil && u.CacheWrite > r.coldAt && u.CacheWrite > u.CacheRead {
			r.styled(&b, ansiDim, coldCacheNote+"\n")
		}
		r.usage = nil
	}
	if terminal {
		r.active = false
	}
	if _, isStatus := e.(event.Status); !isStatus && (b.Len() > 0 || terminal) {
		var c bytes.Buffer
		r.clearStatus(&c)
		c.Write(b.Bytes())
		b = c
	}
	if b.Len() > 0 {
		_, _ = r.w.Write(b.Bytes())
	}
}

// ResetStep makes the next step event be reported through Options.OnStep even
// if it repeats the last one (see Stepper.Reset).
func (r *Renderer) ResetStep() { r.stepper.Reset() }

// Close ensures the output ends with a newline. It is idempotent.
func (r *Renderer) Close() {
	var b bytes.Buffer
	r.clearStatus(&b)
	r.active = false
	r.finish(&b)
	if b.Len() > 0 {
		_, _ = r.w.Write(b.Bytes())
	}
}

func (r *Renderer) finish(b *bytes.Buffer) { r.breakLine(b) }

func (r *Renderer) styled(b *bytes.Buffer, code, s string) {
	if !r.color {
		b.WriteString(s)
		return
	}
	body := strings.TrimSuffix(s, "\n")
	b.WriteString(code + body + ansiReset + s[len(body):])
}

// text streams already-sanitized s. Only a line prefix that could still turn
// out to be a fence line is held back; a line with a 3+ marker run is held
// until its newline, because whether it is a fence depends on the info string.
func (r *Renderer) text(b *bytes.Buffer, s string) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if r.atBOL {
			if r.holding {
				if c == '\n' {
					r.endHeld(b)
					continue
				}
				r.pend = append(r.pend, c)
				if len(r.pend) > maxHold { // absurd line: give up on fence detection
					r.holding = false
					r.beginLine(b, false)
				}
				continue
			}
			if r.collect(c) {
				continue
			}
			if c == '\n' && len(r.pend) == 0 {
				b.WriteByte('\n') // blank line: nothing to dim
				continue
			}
			r.beginLine(b, false)
		}
		if c == '\n' {
			r.endLine(b)
		} else {
			b.WriteByte(c)
		}
	}
}

// collect tries to take c into the held-back line prefix.
func (r *Renderer) collect(c byte) bool {
	switch {
	case (c == ' ' || c == '\t') && r.nmark == 0 && len(r.pend) < maxIndent:
		r.pend = append(r.pend, c)
		return true
	case (c == '`' || c == '~') && (r.nmark == 0 || c == r.mch):
		r.pend = append(r.pend, c)
		r.mch = c
		r.nmark++
		r.holding = r.nmark >= 3
		return true
	}
	return false
}

// beginLine starts the current line, emitting any held-back prefix.
func (r *Renderer) beginLine(b *bytes.Buffer, fenceLine bool) {
	r.lineDim = r.color && (r.inFence || fenceLine)
	if r.lineDim {
		b.WriteString(ansiDim)
	}
	b.Write(r.pend)
	r.pend = r.pend[:0]
	r.nmark, r.mch, r.holding = 0, 0, false
	r.atBOL = false
}

func (r *Renderer) endLine(b *bytes.Buffer) {
	if r.lineDim {
		b.WriteString(ansiReset)
	}
	b.WriteByte('\n')
	r.atBOL, r.lineDim = true, false
}

// endHeld finishes a held line (marker run >= 3), deciding whether it opens
// or closes a fence, and emits it.
func (r *Renderer) endHeld(b *bytes.Buffer) {
	t := strings.TrimLeft(string(r.pend), " \t")
	n := 0
	for n < len(t) && t[n] == r.mch {
		n++
	}
	rest := t[n:]
	fenceLine := false
	if r.inFence {
		fenceLine = true // inside a fence every line is dimmed anyway
		if r.mch == r.fenceCh && n >= r.fenceLen && strings.TrimSpace(rest) == "" {
			defer func() { r.inFence = false }()
		}
	} else if !(r.mch == '`' && strings.Contains(rest, "`")) {
		fenceLine = true
		defer func(ch byte, l int) { r.inFence, r.fenceCh, r.fenceLen = true, ch, l }(r.mch, n)
	}
	r.beginLine(b, fenceLine)
	r.endLine(b)
}

// breakLine ends a partially written line, if any.
func (r *Renderer) breakLine(b *bytes.Buffer) {
	if r.atBOL && len(r.pend) == 0 {
		return
	}
	if r.holding {
		r.endHeld(b)
		return
	}
	if r.atBOL {
		r.beginLine(b, false)
	}
	r.endLine(b)
}

// oneLine sanitizes s and collapses every run of whitespace to one space.
func oneLine(s string) string {
	return strings.Join(strings.Fields(clean(s)), " ")
}

// truncate limits s to maxSummary runes in total, "…" included.
func truncate(s string) string {
	rs := []rune(s)
	if len(rs) <= maxSummary {
		return s
	}
	return string(rs[:maxSummary-1]) + "…"
}

func uniqueSorted(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
