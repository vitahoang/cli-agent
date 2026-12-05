package render

import (
	"bytes"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/event"
)

const (
	dim    = "\x1b[2m"
	yellow = "\x1b[33m"
	red    = "\x1b[31m"
	reset  = "\x1b[0m"
)

func run(color bool, evs ...event.Event) string {
	var b bytes.Buffer
	r := New(&b, Options{Color: color})
	for _, e := range evs {
		r.Handle(e)
	}
	r.Close()
	return b.String()
}

const coldNote = "(cold cache: this reply built the prompt cache, so it was slower)"

func runCold(o Options, evs ...event.Event) string {
	var b bytes.Buffer
	r := New(&b, o)
	for _, e := range evs {
		r.Handle(e)
	}
	r.Close()
	return b.String()
}

func TestColdCacheNote(t *testing.T) {
	reply := func(u event.Usage) []event.Event {
		return []event.Event{event.Text{S: "hi\n"}, u, event.Done{}}
	}
	tty := Options{Color: true, TTY: true, ColdCacheNote: 2000}
	tests := []struct {
		name string
		o    Options
		u    event.Usage
		want bool
	}{
		{"above threshold, writes > reads", tty, event.Usage{CacheRead: 100, CacheWrite: 5000}, true},
		{"reads equal writes", tty, event.Usage{CacheRead: 5000, CacheWrite: 5000}, false},
		{"reads exceed writes", tty, event.Usage{CacheRead: 9000, CacheWrite: 5000}, false},
		{"writes equal threshold", tty, event.Usage{CacheWrite: 2000}, false},
		{"below threshold", tty, event.Usage{CacheWrite: 1999}, false},
		{"threshold 0 is off", Options{Color: true, TTY: true}, event.Usage{CacheWrite: 90000}, false},
		{"non-TTY never", Options{ColdCacheNote: 2000}, event.Usage{CacheWrite: 90000}, false},
		{"non-TTY colour never", Options{Color: true, ColdCacheNote: 2000}, event.Usage{CacheWrite: 90000}, false},
		{"TTY without colour is plain", Options{TTY: true, ColdCacheNote: 2000}, event.Usage{CacheWrite: 90000}, true},
	}
	for _, tc := range tests {
		got := runCold(tc.o, reply(tc.u)...)
		if has := strings.Contains(got, coldNote); has != tc.want {
			t.Errorf("%s: note present=%v want %v: %q", tc.name, has, tc.want, got)
		}
	}
	got := runCold(tty, reply(event.Usage{CacheWrite: 5000})...)
	if want := "hi\n" + dim + coldNote + reset + "\n"; got != want {
		t.Errorf("coloured layout:\n got %q\nwant %q", got, want)
	}
	got = runCold(Options{TTY: true, ColdCacheNote: 1}, reply(event.Usage{CacheWrite: 5000})...)
	if want := "hi\n" + coldNote + "\n"; got != want {
		t.Errorf("plain layout:\n got %q\nwant %q", got, want)
	}
	// An error turn gets no note; the note comes once per turn.
	got = runCold(tty, event.Usage{CacheWrite: 5000}, event.Error{Msg: "x"})
	if strings.Contains(got, coldNote) {
		t.Errorf("note on error turn: %q", got)
	}
	got = runCold(tty, event.Usage{CacheWrite: 5000}, event.Done{}, event.Done{})
	if strings.Count(got, coldNote) != 1 {
		t.Errorf("note repeated: %q", got)
	}
}

func texts(ss ...string) []event.Event {
	var out []event.Event
	for _, s := range ss {
		out = append(out, event.Text{S: s})
	}
	return out
}

func TestGolden(t *testing.T) {
	tests := []struct {
		name  string
		color bool
		evs   []event.Event
		want  string
	}{
		{"text plain", false, texts("hello ", "world"), "hello world\n"},
		{"text color", true, texts("hello"), "hello\n"},
		{"tool nocolor", false, []event.Event{event.Tool{Name: "Bash", Summary: "ls -la"}}, "  ⚙ Bash ls -la\n"},
		{"tool color", true, []event.Event{event.Tool{Name: "Bash", Summary: "ls"}}, dim + "  ⚙ Bash ls" + reset + "\n"},
		{"tool mid-line", false, []event.Event{event.Text{S: "hi"}, event.Tool{Name: "Read", Summary: "a"}}, "hi\n  ⚙ Read a\n"},
		{"tool after newline", false, []event.Event{event.Text{S: "hi\n"}, event.Tool{Name: "Read", Summary: "a"}}, "hi\n  ⚙ Read a\n"},
		{"two tools", false, []event.Event{event.Tool{Name: "A"}, event.Tool{Name: "B"}}, "  ⚙ A\n  ⚙ B\n"},
		{"denied nocolor", false, []event.Event{event.Denied{Tools: []string{"Write", "Bash", "Write"}}},
			"⚠ 3 action(s) denied in this mode (Bash, Write) — Shift+Tab to change mode\n"},
		{"denied color", true, []event.Event{event.Denied{Tools: []string{"Edit"}}},
			yellow + "⚠ 1 action(s) denied in this mode (Edit) — Shift+Tab to change mode" + reset + "\n"},
		{"error nocolor", false, []event.Event{event.Error{Msg: "boom"}}, "✗ boom\n"},
		{"error color", true, []event.Event{event.Text{S: "x"}, event.Error{Msg: "boom"}}, "x\n" + red + "✗ boom" + reset + "\n"},
		{"interrupted nocolor", false, []event.Event{event.Text{S: "x"}, event.Error{Msg: "m", Kind: event.ErrInterrupted}}, "x\n⏹ interrupted\n"},
		{"interrupted color", true, []event.Event{event.Error{Msg: "m", Kind: event.ErrInterrupted}}, dim + "⏹ interrupted" + reset + "\n"},
		{"session silent", false, []event.Event{event.Session{ID: "abc"}}, ""},
		{"done finishes", false, []event.Event{event.Text{S: "a"}, event.Done{}}, "a\n"},
		{"single trailing newline", false, texts("a\n"), "a\n"},
		{"empty", false, nil, ""},
		{"truncate runes", false, []event.Event{event.Tool{Name: "T", Summary: strings.Repeat("é", 130)}},
			"  ⚙ T " + strings.Repeat("é", 119) + "…\n"},
		{"no truncate at 120", false, []event.Event{event.Tool{Name: "T", Summary: strings.Repeat("世", 120)}},
			"  ⚙ T " + strings.Repeat("世", 120) + "\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := run(tc.color, tc.evs...); got != tc.want {
				t.Errorf("got %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestFenceDimming(t *testing.T) {
	want := "before\n" + dim + "```go" + reset + "\n" + dim + "x := 1" + reset + "\n" + dim + "```" + reset + "\nafter\n"
	src := "before\n```go\nx := 1\n```\nafter\n"
	if got := run(true, texts(src)...); got != want {
		t.Errorf("whole: got %q want %q", got, want)
	}
	for i := 0; i <= len(src); i++ {
		if got := run(true, texts(src[:i], src[i:])...); got != want {
			t.Fatalf("split %d: got %q want %q", i, got, want)
		}
	}
	var bytewise []string
	for i := range src {
		bytewise = append(bytewise, src[i:i+1])
	}
	if got := run(true, texts(bytewise...)...); got != want {
		t.Errorf("bytewise: got %q want %q", got, want)
	}
}

func TestFenceNoColorVerbatim(t *testing.T) {
	src := "a\n```\nb\n```\nc\n"
	if got := run(false, texts(src)...); got != src {
		t.Errorf("got %q", got)
	}
}

func TestStreamsImmediately(t *testing.T) {
	var b bytes.Buffer
	r := New(&b, Options{Color: true})
	r.Handle(event.Text{S: "partial words"})
	if b.String() != "partial words" {
		t.Errorf("not streamed: %q", b.String())
	}
	r.Handle(event.Text{S: " `inline`"})
	if b.String() != "partial words `inline`" {
		t.Errorf("not streamed: %q", b.String())
	}
}

func TestNonFenceBacktickLineFlushed(t *testing.T) {
	if got := run(true, texts("`a`\n", "``b\n")...); got != "`a`\n``b\n" {
		t.Errorf("got %q", got)
	}
	if got := run(true, texts("``")...); got != "``\n" {
		t.Errorf("got %q", got)
	}
}

func TestUnclosedFenceReset(t *testing.T) {
	want := dim + "```" + reset + "\n" + dim + "code" + reset + "\n"
	if got := run(true, texts("```\ncode")...); got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestColorEnabled(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if !ColorEnabled(true, env(nil)) {
		t.Error("tty should enable")
	}
	if ColorEnabled(false, env(nil)) {
		t.Error("non-tty should disable")
	}
	if ColorEnabled(true, env(map[string]string{"NO_COLOR": "1"})) {
		t.Error("NO_COLOR should disable")
	}
	if !ColorEnabled(true, env(map[string]string{"NO_COLOR": ""})) {
		t.Error("empty NO_COLOR is unset")
	}
}
