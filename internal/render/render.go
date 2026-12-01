// Package render turns events into terminal output.
package render

import (
	"bytes"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/cli-agent/cli-agent/internal/event"
)

const (
	ansiDim    = "\x1b[2m"
	ansiYellow = "\x1b[33m"
	ansiRed    = "\x1b[31m"
	ansiReset  = "\x1b[0m"

	maxSummary = 120 // runes, including the trailing "…"
	maxIndent  = 8   // leading spaces/tabs held back before a fence marker
	maxHold    = 4096
)

// Options configure a Renderer.
type Options struct{ Color bool }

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
}

// New returns a Renderer writing to w.
func New(w io.Writer, o Options) *Renderer {
	return &Renderer{w: w, color: o.Color, atBOL: true}
}

// Handle renders one event.
func (r *Renderer) Handle(e event.Event) {
	var b bytes.Buffer
	switch e := e.(type) {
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
		r.breakLine(&b)
		r.styled(&b, ansiRed, "✗ "+strings.TrimRight(clean(e.Msg), "\r\n")+"\n")
	case event.Done:
		r.finish(&b)
	}
	if b.Len() > 0 {
		_, _ = r.w.Write(b.Bytes())
	}
}

// Close ensures the output ends with a newline. It is idempotent.
func (r *Renderer) Close() {
	var b bytes.Buffer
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
