package claude

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
)

const sid = "755bbe6e-0908-4dc0-9291-3d611df570a5"

func TestCommand(t *testing.T) {
	b := New()
	for _, m := range []string{"manual", "acceptEdits", "plan", "auto", "bypassPermissions"} {
		want := []string{"claude", "-p", "--output-format", "stream-json", "--verbose",
			"--include-partial-messages", "--permission-mode=" + m, "--permission-prompts", "none",
			"--session-id", sid}
		got, err := b.Command(backend.Request{Prompt: "-hi there", Mode: m, SessionID: sid})
		if err != nil || !reflect.DeepEqual(got.Argv, want) || got.Stdin != "-hi there" {
			t.Errorf("new/%s: %v %v", m, got, err)
		}
		for _, a := range got.Argv {
			if a == "--" || strings.Contains(a, "hi there") {
				t.Errorf("prompt leaked into argv: %v", got.Argv)
			}
		}
		want[9] = "--resume"
		got, err = b.Command(backend.Request{Prompt: "-hi there", Mode: m, SessionID: sid, Resume: true})
		if err != nil || !reflect.DeepEqual(got.Argv, want) || got.Stdin != "-hi there" {
			t.Errorf("resume/%s: %v %v", m, got, err)
		}
	}
}

func TestCommandErrors(t *testing.T) {
	b := New()
	for name, req := range map[string]backend.Request{
		"resume no id": {Mode: "manual", Resume: true},
		"new no id":    {Mode: "manual"},
		"unknown mode": {Mode: "yolo", SessionID: sid},
		"empty mode":   {SessionID: sid},
	} {
		if _, err := b.Command(req); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestHints(t *testing.T) {
	b := New()
	if b.LoginHint() != "claude auth login" {
		t.Error(b.LoginHint())
	}
	if h := b.InstallHint(); h == "" || strings.Contains(h, "\n") {
		t.Errorf("%q", h)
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
	found := false
	for _, b := range backend.All() {
		found = found || b.Name() == "claude"
	}
	if !found {
		t.Fatal("claude not in All()")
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
		event.Status{Phase: event.Connecting}, event.Status{Phase: event.Thinking},
		event.Status{Phase: event.Answering}, event.Text{S: "hello from claude"}, event.Usage{CacheRead: 11837, CacheWrite: 17335}, event.Done{}}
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
	if !reflect.DeepEqual(got[n-3:], []event.Event{event.Denied{Tools: []string{"Write"}}, event.Usage{CacheRead: 40919, CacheWrite: 18103}, event.Done{}}) {
		t.Fatalf("tail %#v", got[n-3:])
	}
	var tools, denied int
	for _, e := range got {
		switch v := e.(type) {
		case event.Tool:
			tools++
			if v.Name != "Write" || v.Summary != "/tmp/project/note.txt" {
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

const charIdx = 7

func TestFixtureToolDeniedSequence(t *testing.T) {
	got := fixture(t, "tool_denied.jsonl")
	if len(got) != 11 {
		t.Fatalf("got %#v", got)
	}
	if _, ok := got[charIdx].(event.Text); !ok {
		t.Fatalf("text %#v", got[charIdx])
	}
	want := []event.Event{event.Session{ID: sid},
		event.Status{Phase: event.Connecting}, event.Status{Phase: event.Thinking},
		event.Status{Phase: event.Running, Detail: "Write"},
		event.Tool{Name: "Write", Summary: "/tmp/project/note.txt"},
		event.Status{Phase: event.Thinking}, // after the tool result; the thinking block adds nothing new
		event.Status{Phase: event.Answering},
		got[charIdx], event.Denied{Tools: []string{"Write"}}, event.Usage{CacheRead: 40919, CacheWrite: 18103}, event.Done{}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestFixtureError(t *testing.T) {
	got := fixture(t, "error.jsonl")
	want := event.Error{Msg: "No conversation found with session ID: 00000000-0000-4000-8000-000000000000"}
	want.Kind = event.ErrUnknownSession
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %#v", got)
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
	want := []event.Event{event.Status{Phase: event.Answering}, event.Text{S: "a" + "not json at all\n"}, event.Done{}}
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

func TestDeniedOneEntryPerDenial(t *testing.T) {
	in := `{"type":"result","is_error":false,"permission_denials":[{"tool_name":"Write"},{"tool_name":"Write"}]}` + "\n"
	want := []event.Event{event.Denied{Tools: []string{"Write", "Write"}}, event.Done{}}
	if got := parse(t, in); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestTolerantSubParts(t *testing.T) {
	for name, in := range map[string]string{
		"user string content":      `{"type":"user","message":{"role":"user","content":"hello"}}`,
		"assistant string content": `{"type":"assistant","message":{"content":"hello"}}`,
		"non-string result":        `{"type":"result","is_error":false,"result":{"a":1}}`,
		"errors of objects":        `{"type":"result","is_error":false,"errors":[{"code":1}]}`,
		"non-object input":         `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"X","input":"str"}]}}`,
		"stream event string":      `{"type":"stream_event","event":"x"}`,
	} {
		for _, e := range parse(t, in+"\n") {
			if _, ok := e.(event.Text); ok {
				t.Errorf("%s: raw dump %#v", name, e)
			}
		}
	}
	// coercions
	got := parse(t, `{"type":"result","is_error":true,"errors":[{"code":1}],"result":"fallback"}`+"\n")
	if !reflect.DeepEqual(got, []event.Event{event.Error{Msg: "fallback"}}) {
		t.Fatalf("errors-of-objects coercion: %#v", got)
	}
	got = parse(t, `{"type":"result","is_error":true,"result":{"a":1}}`+"\n")
	if !reflect.DeepEqual(got, []event.Event{event.Error{Msg: "error"}}) {
		t.Fatalf("non-string result: %#v", got)
	}
	got = parse(t, `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"X","input":"str"}]}}`+"\n")
	if !reflect.DeepEqual(got, []event.Event{event.Tool{Name: "X"}}) {
		t.Fatalf("non-object input: %#v", got)
	}
}

func TestTwoToolUsesInOneMessage(t *testing.T) {
	in := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"A","input":{"command":"ls"}},{"type":"text","text":"x"},{"type":"tool_use","name":"B","input":{"file_path":"/f"}}]}}` + "\n"
	want := []event.Event{event.Tool{Name: "A", Summary: "ls"}, event.Tool{Name: "B", Summary: "/f"}}
	if got := parse(t, in); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestErrorResultWithDenials(t *testing.T) {
	in := `{"type":"result","is_error":true,"errors":["boom"],"permission_denials":[{"tool_name":"Bash"}]}` + "\n"
	want := []event.Event{event.Denied{Tools: []string{"Bash"}}, event.Error{Msg: "boom"}}
	if got := parse(t, in); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestErrorKinds(t *testing.T) {
	for msg, want := range map[string]event.ErrKind{
		"boom":                        event.ErrOther,
		"Not logged in":               event.ErrNotLoggedIn,
		"Please run /login":           event.ErrNotLoggedIn,
		"Invalid API key":             event.ErrNotLoggedIn,
		"OAuth Authentication failed": event.ErrNotLoggedIn,
		"No conversation found with session ID: x": event.ErrUnknownSession,
	} {
		in := `{"type":"result","is_error":true,"errors":["` + msg + `"]}` + "\n"
		got := parse(t, in)
		if len(got) != 1 || got[0] != (event.Error{Msg: msg, Kind: want}) {
			t.Errorf("%q: %#v", msg, got)
		}
	}
}

// Every fixture ends with exactly one terminal event, after any Denied.
func TestFixtureTerminalContract(t *testing.T) {
	for _, name := range []string{"text.jsonl", "tool_denied.jsonl", "error.jsonl"} {
		got := fixture(t, name)
		terms := 0
		for i, e := range got {
			switch e.(type) {
			case event.Done, event.Error:
				terms++
				if i != len(got)-1 {
					t.Errorf("%s: terminal event not last: %#v", name, got)
				}
			}
		}
		if terms != 1 {
			t.Errorf("%s: %d terminal events", name, terms)
		}
	}
}

func TestNoResultNoTerminal(t *testing.T) {
	got := parse(t, `{"type":"system","subtype":"init","session_id":"s"}`+"\n")
	if !reflect.DeepEqual(got, []event.Event{event.Session{ID: "s"}, event.Status{Phase: event.Connecting}}) {
		t.Fatalf("%#v", got)
	}
}

func TestStatusEvents(t *testing.T) {
	cs := func(typ, extra string) string {
		return `{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"` + typ + `"` + extra + `}}}` + "\n"
	}
	ms := `{"type":"stream_event","event":{"type":"message_start"}}` + "\n"
	user := `{"type":"user","message":{"role":"user","content":[{"type":"tool_result"}]}}` + "\n"
	th, tool, tx := event.Status{Phase: event.Thinking}, event.Status{Phase: event.Running, Detail: "Bash"}, event.Status{Phase: event.Answering}
	for name, tc := range map[string]struct {
		in   string
		want []event.Event
	}{
		"thinking block alone":    {cs("thinking", ""), []event.Event{th}},
		"message_start then text": {ms + cs("text", ""), []event.Event{th, tx}},
		"dedup repeated":          {ms + cs("thinking", "") + ms, []event.Event{th}},
		"tool then user":          {cs("tool_use", `,"name":"Bash"`) + user, []event.Event{tool, th}},
		"tool name missing":       {cs("tool_use", ""), []event.Event{event.Status{Phase: event.Running}}},
		"text twice once":         {cs("text", "") + cs("text", ""), []event.Event{tx}},
		"answer then new message": {cs("text", "") + ms, []event.Event{tx, th}},
		"running then message":    {cs("tool_use", `,"name":"Bash"`) + ms, []event.Event{tool}},
		"text_delta without start": {`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"a"}}}` + "\n",
			[]event.Event{tx, event.Text{S: "a"}}},
	} {
		if got := parse(t, tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %#v", name, got)
		}
	}
}

// The main session's process gets the per-tab env hook through its own
// --settings file, cold and warm; without one, no flag.
func TestSettingsFlag(t *testing.T) {
	b := New()
	req := backend.Request{Mode: "manual", SessionID: sid, Settings: filepath.Join(t.TempDir(), "claude-settings.json")}
	for _, warm := range []bool{false, true} {
		argv, err := b.argv(req, warm)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.Index(argv, "--settings")
		if i < 0 || i+1 >= len(argv) || argv[i+1] != req.Settings {
			t.Errorf("warm=%v: %v", warm, argv)
		}
	}
	argv, _ := b.argv(backend.Request{Mode: "manual", SessionID: sid}, true)
	if slices.Contains(argv, "--settings") {
		t.Errorf("no settings: %v", argv)
	}
	req.Settings = "relative.json"
	if _, err := b.argv(req, true); err == nil {
		t.Error("a relative settings path must be refused")
	}
	req.Settings = "-x"
	if _, err := b.Command(req); err == nil {
		t.Error("a settings path starting with - must be refused")
	}
}
