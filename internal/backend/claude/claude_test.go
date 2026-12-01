package claude

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/cli-agent/cli-agent/internal/backend"
	"github.com/cli-agent/cli-agent/internal/event"
)

const sid = "816b26e7-cbe1-4bd5-9fa2-b744d76d776c"

func TestCommand(t *testing.T) {
	b := New()
	for _, m := range []string{"manual", "acceptEdits", "plan", "auto", "bypassPermissions"} {
		want := []string{"claude", "-p", "--output-format", "stream-json", "--verbose",
			"--include-partial-messages", "--permission-mode", m, "--permission-prompts", "none",
			"--session-id", sid, "--", "-hi there"}
		got := b.Command(backend.Request{Prompt: "-hi there", Mode: m, SessionID: sid})
		if !reflect.DeepEqual(got, want) {
			t.Errorf("new/%s:\n got %v\nwant %v", m, got, want)
		}
		want[10] = "--resume"
		got = b.Command(backend.Request{Prompt: "-hi there", Mode: m, SessionID: sid, Resume: true})
		if !reflect.DeepEqual(got, want) {
			t.Errorf("resume/%s:\n got %v\nwant %v", m, got, want)
		}
	}
}

func TestMetadata(t *testing.T) {
	b := New()
	if b.Name() != "claude" || b.Binary() != "claude" {
		t.Fatal("name/binary")
	}
	ms := b.Modes()
	if ms[0].Name != "manual" || ms[0].Dangerous || len(ms) != 5 {
		t.Fatalf("modes %v", ms)
	}
	if last := ms[4]; last.Name != "bypassPermissions" || !last.Dangerous {
		t.Fatalf("last mode %v", last)
	}
	if b.SessionStyle() != backend.Preset || !b.ModeChangeOnResume() {
		t.Fatal("style/resume")
	}
}

func TestRegistry(t *testing.T) {
	if g, ok := backend.Get("claude"); !ok || g.Name() != "claude" {
		t.Fatal("claude not registered")
	}
	if all := backend.All(); len(all) == 0 || all[0].Name() != "claude" {
		t.Fatalf("All: %v", all)
	}
	if _, ok := backend.Get("nope"); ok {
		t.Fatal("unexpected")
	}
}

// parse runs Parse on s and returns the events with consecutive Text merged.
func parse(t *testing.T, s string) []event.Event {
	t.Helper()
	ch := make(chan event.Event, 1024)
	if err := New().Parse(strings.NewReader(s), ch); err != nil {
		t.Fatal(err)
	}
	close(ch)
	var out []event.Event
	for e := range ch {
		if tx, ok := e.(event.Text); ok && len(out) > 0 {
			if p, ok := out[len(out)-1].(event.Text); ok {
				out[len(out)-1] = event.Text{S: p.S + tx.S}
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

func fixture(t *testing.T, name string) []event.Event {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return parse(t, string(b))
}

func TestFixtureText(t *testing.T) {
	want := []event.Event{event.Session{ID: "8cacf842-1565-4067-b0bb-e76415f96dc4"},
		event.Text{S: "hello from claude"}, event.Done{}}
	if got := fixture(t, "text.jsonl"); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestFixtureToolDenied(t *testing.T) {
	got := fixture(t, "tool_denied.jsonl")
	if s, ok := got[0].(event.Session); !ok || s.ID != sid {
		t.Fatalf("first %#v", got[0])
	}
	n := len(got)
	if !reflect.DeepEqual(got[n-2:], []event.Event{event.Denied{Tools: []string{"Write"}}, event.Done{}}) {
		t.Fatalf("tail %#v", got[n-2:])
	}
	var tools, denied int
	for _, e := range got {
		switch v := e.(type) {
		case event.Tool:
			tools++
			if v.Name != "Write" || v.Summary != "/home/user/project/note.txt" {
				t.Errorf("tool %#v", v)
			}
		case event.Denied:
			denied++
		}
	}
	if tools != 1 || denied != 1 {
		t.Fatalf("tools=%d denied=%d", tools, denied)
	}
}

func TestFixtureError(t *testing.T) {
	got := fixture(t, "error.jsonl")
	want := event.Error{Msg: "No conversation found with session ID: 00000000-0000-4000-8000-000000000000"}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %#v", got)
	}
	if !IsUnknownSession(want) || IsUnknownSession(event.Error{Msg: "boom"}) {
		t.Fatal("IsUnknownSession")
	}
}

func TestErrorFromResultField(t *testing.T) {
	got := parse(t, `{"type":"result","is_error":true,"result":"rate limited"}`+"\n")
	if len(got) != 1 || got[0] != (event.Error{Msg: "rate limited"}) {
		t.Fatalf("%#v", got)
	}
}

func TestToolSummaryKeys(t *testing.T) {
	line := func(in string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"X","input":` + in + `}]}}` + "\n"
	}
	for in, want := range map[string]string{
		`{"command":"ls"}`: "ls", `{"pattern":"a*"}`: "a*", `{"url":"http://x"}`: "http://x",
		`{"description":"d"}`: "d", `{}`: "",
	} {
		got := parse(t, line(in))
		if got[0] != (event.Tool{Name: "X", Summary: want}) {
			t.Errorf("%s: %#v", in, got)
		}
	}
	long := parse(t, line(`{"command":"`+strings.Repeat("a", 300)+`"}`))
	if len(long[0].(event.Tool).Summary) != 120 {
		t.Error("summary not truncated to 120")
	}
}

func TestUnknownIgnoredMalformedSurfaced(t *testing.T) {
	in := `{"type":"brand_new","x":1}` + "\n" +
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"a"}}}` + "\n" +
		"not json at all\n" +
		`{"type":"system","subtype":"hook_started"}` + "\n\n" +
		`{"type":"result","subtype":"success"}`
	want := []event.Event{event.Text{S: "a" + "not json at all\n"}, event.Done{}}
	if got := parse(t, in); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestLongLine(t *testing.T) {
	big := strings.Repeat("x", 5<<20)
	got := parse(t, big+"\n")
	if len(got) != 1 || len(got[0].(event.Text).S) != len(big)+1 {
		t.Fatal("long line mangled")
	}
}
