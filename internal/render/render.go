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

	maxSummary = 120
)

// Options configure a Renderer.
type Options struct{ Color bool }

// ColorEnabled reports whether ANSI colour should be used: the output must be
// a TTY and NO_COLOR must be unset or empty (https://no-color.org).
func ColorEnabled(isTTY bool, getenv func(string) string) bool {
	return isTTY && getenv("NO_COLOR") == ""
}

// Renderer writes events to w. It is not safe for concurrent use.
type Renderer struct {
	w     io.Writer
	color bool

	inFence   bool   // between an opening and closing ``` line
	atBOL     bool   // no byte of the current line has been emitted yet
	pend      []byte // leading backticks of the current line, held back until we know if it is a fence
	lineFence bool   // current line is a ``` line
	lineDim   bool   // current line was opened with the dim code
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
		r.text(&b, e.S)
	case event.Tool:
		r.breakLine(&b)
		r.styled(&b, ansiDim, "  ⚙ "+strings.TrimSpace(e.Name+" "+truncate(e.Summary))+"\n")
	case event.Denied:
		r.breakLine(&b)
		names := uniqueSorted(e.Tools)
		r.styled(&b, ansiYellow, fmt.Sprintf("⚠ %d action(s) denied in this mode (%s) — Shift+Tab to change mode\n",
			len(e.Tools), strings.Join(names, ", ")))
	case event.Error:
		r.breakLine(&b)
		r.styled(&b, ansiRed, "✗ "+e.Msg+"\n")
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

// text streams s. Only lines starting with backticks are held back (at most
// two bytes) until they are known to be fence lines or not.
func (r *Renderer) text(b *bytes.Buffer, s string) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if r.atBOL {
			if c == '`' && len(r.pend) < 3 {
				r.pend = append(r.pend, c)
				if len(r.pend) == 3 {
					r.lineFence = true
					r.beginLine(b)
				}
				continue
			}
			if c == '\n' && len(r.pend) == 0 {
				b.WriteByte('\n') // blank line: nothing to dim
				continue
			}
			r.beginLine(b)
		}
		if c == '\n' {
			r.endLine(b)
		} else {
			b.WriteByte(c)
		}
	}
}

// beginLine starts the current line, emitting any held-back backticks.
func (r *Renderer) beginLine(b *bytes.Buffer) {
	r.lineDim = r.color && (r.inFence || r.lineFence)
	if r.lineDim {
		b.WriteString(ansiDim)
	}
	b.Write(r.pend)
	r.pend = r.pend[:0]
	r.atBOL = false
}

func (r *Renderer) endLine(b *bytes.Buffer) {
	if r.lineDim {
		b.WriteString(ansiReset)
	}
	b.WriteByte('\n')
	if r.lineFence {
		r.inFence = !r.inFence
	}
	r.atBOL, r.lineFence, r.lineDim = true, false, false
}

// breakLine ends a partially written line, if any.
func (r *Renderer) breakLine(b *bytes.Buffer) {
	if r.atBOL && len(r.pend) == 0 {
		return
	}
	if r.atBOL {
		r.beginLine(b)
	}
	r.endLine(b)
}

func truncate(s string) string {
	rs := []rune(s)
	if len(rs) <= maxSummary {
		return s
	}
	return string(rs[:maxSummary]) + "…"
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
