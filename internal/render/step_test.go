package render

import (
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/event"
)

func TestStepperNames(t *testing.T) {
	var s Stepper
	steps := []struct {
		e    event.Event
		want string
		ok   bool
	}{
		{event.Status{Phase: event.Connecting}, "thinking", true},
		{event.Status{Phase: event.Thinking}, "", false}, // unchanged
		{event.Status{Phase: event.Running, Detail: "Bash"}, "Bash", true},
		{event.Tool{Name: "Bash", Summary: "npm   test\n"}, "Bash: npm test", true},
		{event.Status{Phase: event.Thinking}, "thinking", true},
		{event.Status{Phase: event.Answering}, "writing reply", true},
		{event.Text{S: "hi"}, "", false},
		{event.Done{}, "", false},
	}
	for i, c := range steps {
		got, ok := s.Observe(c.e)
		if got != c.want || ok != c.ok {
			t.Errorf("step %d (%T): got %q,%v want %q,%v", i, c.e, got, ok, c.want, c.ok)
		}
	}
}

func TestStepperTextWithoutStatusIsWriting(t *testing.T) {
	var s Stepper
	if got, ok := s.Observe(event.Text{S: "x"}); !ok || got != "writing reply" {
		t.Fatalf("got %q,%v", got, ok)
	}
}

// The step's tool name is cut exactly as the renderer's in-stream status cuts it.
func TestStepCutMatchesInStreamStatus(t *testing.T) {
	long := strings.Repeat("x", 100)
	var s Stepper
	got, _ := s.Observe(event.Status{Phase: event.Running, Detail: long})

	rig := newRig(true)
	rig.r.Handle(st(event.Running, long))
	want := bar(0, "running "+got+"… 0s")
	if out := rig.take(); out != want {
		t.Errorf("in-stream %q\nwant        %q", out, want)
	}
}

func TestToolStepFitsWidth(t *testing.T) {
	// the shell's line is "⠼ agent · m:ss · <step>": the step gets what the
	// width leaves after that prefix
	s := Stepper{Width: StatusPrefixWidth + 20}
	s.Observe(event.Status{Phase: event.Running, Detail: "Edit"})
	got, _ := s.Observe(event.Tool{Name: "Edit", Summary: "internal/cli/ask.go and more and more"})
	if n := len([]rune(got)); n != 20 || !strings.HasSuffix(got, "…") || !strings.HasPrefix(got, "Edit: internal") {
		t.Errorf("got %q (%d runes)", got, n)
	}
}

func TestToolStepNoArg(t *testing.T) {
	var s Stepper
	got, _ := s.Observe(event.Tool{Name: "Read"})
	if got != "Read" {
		t.Errorf("got %q", got)
	}
}

// The renderer reports step changes through Options.OnStep, whether or not
// its in-stream status is on.
func TestRendererOnStep(t *testing.T) {
	var steps []string
	var b strings.Builder
	r := New(&b, Options{OnStep: func(s string) { steps = append(steps, s) }})
	r.Handle(event.Status{Phase: event.Thinking})
	r.Handle(event.Status{Phase: event.Running, Detail: "Bash"})
	r.Handle(event.Tool{Name: "Bash", Summary: "ls"})
	r.Handle(event.Text{S: "done\n"})
	want := "thinking|Bash|Bash: ls|writing reply"
	if got := strings.Join(steps, "|"); got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestStatusPrefixWidth(t *testing.T) {
	// "⠼ agent · mm:ss · "
	if n := len([]rune("⠼ agent · 59:59 · ")); n != StatusPrefixWidth {
		t.Fatalf("StatusPrefixWidth = %d, the prefix is %d runes", StatusPrefixWidth, n)
	}
}

func TestStepperResetReportsTheSameStepAgain(t *testing.T) {
	var s Stepper
	s.Observe(event.Status{Phase: event.Thinking})
	if _, ok := s.Observe(event.Status{Phase: event.Thinking}); ok {
		t.Fatal("repeat reported")
	}
	s.Reset()
	if got, ok := s.Observe(event.Status{Phase: event.Thinking}); !ok || got != "thinking" {
		t.Fatalf("after Reset: %q %v", got, ok)
	}
}
