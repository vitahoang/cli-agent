package render

import (
	"bytes"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/event"
)

const (
	clr    = "\r\x1b[2K"
	orange = "\x1b[38;5;208m"
)

var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// bar is the expected status line for frame i with text s (elapsed included).
func bar(i int, s string) string {
	return clr + orange + frames[i%len(frames)] + reset + " " + dim + s + reset
}

type statusRig struct {
	b   bytes.Buffer
	now time.Time
	r   *Renderer
}

func newRig(status bool) *statusRig {
	s := &statusRig{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	s.r = New(&s.b, Options{Color: true, Status: status, Now: func() time.Time { return s.now }})
	return s
}

func (s *statusRig) advance(d time.Duration) { s.now = s.now.Add(d) }
func (s *statusRig) tick()                   { s.r.Tick(s.now) }
func (s *statusRig) take() string            { o := s.b.String(); s.b.Reset(); return o }

func st(p event.StatusPhase, d string) event.Status { return event.Status{Phase: p, Detail: d} }

func TestStatusConnectingTickThenAnswerClears(t *testing.T) {
	s := newRig(true)
	s.r.Handle(st(event.Connecting, ""))
	s.advance(time.Second)
	s.tick()
	s.advance(2 * time.Second)
	s.tick()
	s.r.Handle(st(event.Answering, ""))
	s.r.Handle(event.Text{S: "hello"})
	s.r.Close()
	want := bar(0, "connecting… 0s") + bar(1, "connecting… 1s") + bar(2, "connecting… 3s") + clr + "hello\n"
	if got := s.take(); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestStatusAfterToolLineOnOwnLine(t *testing.T) {
	s := newRig(true)
	s.r.Handle(st(event.Running, "Bash"))
	s.r.Handle(event.Tool{Name: "Bash", Summary: "ls"})
	s.advance(time.Second)
	s.tick()
	want := bar(0, "running Bash… 0s") + clr + dim + "  ⚙ Bash ls" + reset + "\n" + bar(1, "running Bash… 1s")
	if got := s.take(); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestStatusNotDrawnMidLine(t *testing.T) {
	s := newRig(true)
	s.r.Handle(st(event.Answering, ""))
	s.r.Handle(event.Text{S: "hi"})
	s.r.Handle(st(event.Running, "Read"))
	s.tick()
	if got := s.take(); got != "hi" {
		t.Fatalf("status drawn mid-line: %q", got)
	}
	s.r.Handle(event.Tool{Name: "Read", Summary: "a"})
	s.tick()
	want := "\n" + dim + "  ⚙ Read a" + reset + "\n" + bar(0, "running Read… 0s")
	if got := s.take(); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestStatusCloseAndDoneClear(t *testing.T) {
	for name, end := range map[string]func(*Renderer){
		"close": func(r *Renderer) { r.Close() },
		"done":  func(r *Renderer) { r.Handle(event.Done{}) },
		"error": func(r *Renderer) { r.Handle(event.Error{Msg: "x"}) },
	} {
		s := newRig(true)
		s.r.Handle(st(event.Thinking, ""))
		end(s.r)
		s.advance(time.Second)
		s.tick() // finished: nothing comes back
		s.r.Close()
		got := s.take()
		pre := bar(0, "thinking… 0s") + clr
		if len(got) < len(pre) || got[:len(pre)] != pre {
			t.Errorf("%s: got %q", name, got)
		}
		if name != "error" && got != pre {
			t.Errorf("%s: extra output %q", name, got)
		}
	}
}

func TestStatusDeniedClearsFirst(t *testing.T) {
	s := newRig(true)
	s.r.Handle(st(event.Thinking, ""))
	s.r.Handle(event.Denied{Tools: []string{"Write"}})
	want := bar(0, "thinking… 0s") + clr + yellow + "⚠ 1 action(s) denied in this mode (Write) — Shift+Tab to change mode" + reset + "\n"
	if got := s.take(); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestStatusDisabledIsByteIdentical(t *testing.T) {
	evs := []event.Event{event.Text{S: "a "}, event.Tool{Name: "Bash", Summary: "ls"}, event.Denied{Tools: []string{"W"}}, event.Text{S: "b"}, event.Done{}}
	with := []event.Event{st(event.Connecting, ""), st(event.Thinking, ""), evs[0], st(event.Running, "Bash"), evs[1], st(event.Thinking, ""), evs[2], st(event.Answering, ""), evs[3], evs[4]}
	for _, color := range []bool{false, true} {
		var a, b bytes.Buffer
		ra := New(&a, Options{Color: color})
		rb := New(&b, Options{Color: color, Status: false})
		for _, e := range evs {
			ra.Handle(e)
		}
		for _, e := range with {
			rb.Handle(e)
			rb.Tick(time.Now())
		}
		ra.Close()
		rb.Close()
		if a.String() != b.String() {
			t.Errorf("color=%v: %q != %q", color, a.String(), b.String())
		}
	}
	// Status needs colour too.
	var b bytes.Buffer
	r := New(&b, Options{Status: true})
	r.Handle(st(event.Thinking, ""))
	r.Tick(time.Now())
	r.Close()
	if b.Len() != 0 {
		t.Errorf("status without colour: %q", b.String())
	}
}

func TestStatusSanitizedDetail(t *testing.T) {
	s := newRig(true)
	s.r.Handle(st(event.Running, "Ba\x1b[31msh\n\x07x"))
	if got, want := s.take(), bar(0, "running Bash x… 0s"); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestStatusElapsedAndPhaseStart(t *testing.T) {
	s := newRig(true)
	s.r.Handle(st(event.Connecting, ""))
	s.advance(5 * time.Second)
	s.r.Handle(st(event.Connecting, "")) // same phase: timer keeps running
	s.advance(999 * time.Millisecond)
	s.tick()
	s.r.Handle(st(event.Thinking, "")) // new phase: timer restarts
	s.advance(61 * time.Second)
	s.tick()
	s.now = s.now.Add(-time.Hour)
	s.tick() // clock going backwards never shows a negative number
	want := bar(0, "connecting… 0s") + bar(1, "connecting… 5s") + bar(2, "connecting… 5s") +
		bar(3, "thinking… 0s") + bar(4, "thinking… 61s") + bar(5, "thinking… 0s")
	if got := s.take(); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestStatusReappearsBetweenTurns(t *testing.T) {
	s := newRig(true)
	s.r.Handle(st(event.Answering, ""))
	s.r.Handle(event.Text{S: "ok\n"})
	s.r.Handle(st(event.Thinking, ""))
	want := "ok\n" + bar(0, "thinking… 0s")
	if got := s.take(); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// The shell-side watcher (attach) draws the same line the renderer does,
// from a turn's status file: same wording, same frames, same layout.
func TestStatusLineIsWhatTickDraws(t *testing.T) {
	s := newRig(true)
	s.r.Handle(st(event.Running, "Bash"))
	s.take()
	s.advance(3 * time.Second)
	s.tick()
	text, ok := StatusWording(false, ToolStep("Bash", "ls", 0))
	if !ok {
		t.Fatal("no wording for a tool step")
	}
	if got, want := StatusLine(1, text, 3), s.take(); got != want {
		t.Errorf("StatusLine = %q, Tick drew %q", got, want)
	}
}

func TestStatusWording(t *testing.T) {
	for _, c := range []struct {
		waiting bool
		step    string
		want    string
		ok      bool
	}{
		{false, "", "connecting…", true},
		{false, StepThinking, "thinking…", true},
		{false, "Bash: npm test", "running Bash…", true},
		{false, "Read", "running Read…", true},
		{true, StepWaiting, "waiting for another tab…", true},
		{false, StepWriting, "", false}, // the renderer clears its line when the answer starts
	} {
		got, ok := StatusWording(c.waiting, c.step)
		if got != c.want || ok != c.ok {
			t.Errorf("StatusWording(%v, %q) = %q, %v; want %q, %v", c.waiting, c.step, got, ok, c.want, c.ok)
		}
	}
}
