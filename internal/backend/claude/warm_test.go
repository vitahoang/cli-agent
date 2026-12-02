package claude

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
)

var _ backend.Warmer = (*Claude)(nil)

func TestWarmCommand(t *testing.T) {
	b := New()
	base := []string{"claude", "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--permission-mode", "manual", "--permission-prompts", "none"}
	cases := []struct {
		name string
		req  backend.Request
		tail []string
	}{
		{"new", backend.Request{Mode: "manual", SessionID: sid}, []string{"--session-id", sid}},
		{"resume", backend.Request{Mode: "manual", SessionID: sid, Resume: true}, []string{"--resume", sid}},
		{"model", backend.Request{Mode: "manual", SessionID: sid, Model: "opus"}, []string{"--session-id", sid, "--model=opus"}},
		{"nomcp", backend.Request{Mode: "manual", SessionID: sid, NoMCP: true}, []string{"--session-id", sid, "--strict-mcp-config"}},
		{"both", backend.Request{Mode: "manual", SessionID: sid, Resume: true, Model: "m", NoMCP: true},
			[]string{"--resume", sid, "--model=m", "--strict-mcp-config"}},
	}
	for _, c := range cases {
		got, err := b.WarmCommand(c.req)
		want := append(append([]string{}, base...), c.tail...)
		if err != nil || !reflect.DeepEqual(got.Argv, want) || got.Stdin != "" {
			t.Errorf("%s: %v %v", c.name, got, err)
		}
	}
	for name, req := range map[string]backend.Request{
		"no id": {Mode: "manual"}, "resume no id": {Mode: "manual", Resume: true}, "bad mode": {Mode: "yolo", SessionID: sid},
	} {
		if _, err := b.WarmCommand(req); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestCommandModelNoMCP(t *testing.T) {
	got, err := New().Command(backend.Request{Prompt: "p", Mode: "plan", SessionID: sid, Model: "sonnet", NoMCP: true})
	want := []string{"claude", "-p", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--permission-mode", "plan", "--permission-prompts", "none",
		"--session-id", sid, "--model=sonnet", "--strict-mcp-config"}
	if err != nil || !reflect.DeepEqual(got.Argv, want) {
		t.Errorf("%v %v", got.Argv, err)
	}
}

func TestEncodings(t *testing.T) {
	b := New()
	prompt := "say \"hi\"\nline2\t\\ 世界 🙂 <b>&</b>  "
	line := b.EncodeTurn(prompt)
	if len(line) == 0 || line[len(line)-1] != '\n' || strings.Count(string(line), "\n") != 1 {
		t.Fatalf("not one line: %q", line)
	}
	var turn struct {
		Type    string `json:"type"`
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(line, &turn); err != nil || turn.Type != "user" || turn.Message.Role != "user" || turn.Message.Content != prompt {
		t.Errorf("%+v %v", turn, err)
	}

	line, err := b.EncodeSetMode("acceptEdits", "m1")
	if err != nil || line[len(line)-1] != '\n' {
		t.Fatalf("%q %v", line, err)
	}
	var cr struct {
		Type      string `json:"type"`
		RequestID string `json:"request_id"`
		Request   struct {
			Subtype string `json:"subtype"`
			Mode    string `json:"mode"`
		} `json:"request"`
	}
	if err := json.Unmarshal(line, &cr); err != nil || cr.Type != "control_request" || cr.RequestID != "m1" ||
		cr.Request.Subtype != "set_permission_mode" || cr.Request.Mode != "acceptEdits" {
		t.Errorf("%+v %v", cr, err)
	}
	if _, err := b.EncodeSetMode("yolo", "x"); err == nil {
		t.Error("unknown mode accepted")
	}

	line = b.EncodeInterrupt("i\"1")
	cr.Request.Mode = ""
	if line[len(line)-1] != '\n' || json.Unmarshal(line, &cr) != nil || cr.RequestID != "i\"1" || cr.Request.Subtype != "interrupt" {
		t.Errorf("%q %+v", line, cr)
	}
}

// turn runs one ParseTurn call and returns its events and error.
func turn(t *testing.T, r *bufio.Reader) ([]event.Event, error) {
	t.Helper()
	ch := make(chan event.Event, 1024)
	err := New().ParseTurn(r, ch)
	close(ch)
	var evs []event.Event
	for e := range ch {
		evs = append(evs, e)
	}
	return evs, err
}

func textOf(evs []event.Event) string {
	var s string
	for _, e := range evs {
		if t, ok := e.(event.Text); ok {
			s += t.S
		}
	}
	return s
}

func TestParseTurnTwoTurns(t *testing.T) {
	f, err := os.Open("testdata/warm_two_turns.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := bufio.NewReader(f)

	evs1, err := turn(t, r)
	if err != nil {
		t.Fatal(err)
	}
	if textOf(evs1) != "Got it: plum." {
		t.Errorf("turn1 text %q", textOf(evs1))
	}
	if _, ok := evs1[len(evs1)-1].(event.Done); !ok {
		t.Errorf("turn1 last %#v", evs1[len(evs1)-1])
	}
	if s, ok := evs1[0].(event.Session); !ok || s.ID != "be6e4af9-1eaf-4869-870e-f278f0bcb6fa" {
		t.Errorf("turn1 first %#v", evs1[0])
	}

	evs2, err := turn(t, r)
	if err != nil {
		t.Fatal(err)
	}
	if textOf(evs2) != "Plum" {
		t.Errorf("turn2 text %q", textOf(evs2))
	}
	if _, ok := evs2[len(evs2)-1].(event.Done); !ok {
		t.Errorf("turn2 last %#v", evs2[len(evs2)-1])
	}
	if s, ok := evs2[0].(event.Session); !ok || s.ID == "" {
		t.Errorf("turn2 first %#v", evs2[0])
	}
	for _, evs := range [][]event.Event{evs1, evs2} {
		n := 0
		for _, e := range evs {
			switch e.(type) {
			case event.Done, event.Error:
				n++
			}
		}
		if n != 1 {
			t.Errorf("terminal events: %d", n)
		}
	}

	evs3, err := turn(t, r)
	if err != io.EOF || len(evs3) != 0 {
		t.Errorf("third call: %v %v", evs3, err)
	}
}

func TestParseTurnInterrupt(t *testing.T) {
	f, err := os.Open("testdata/warm_interrupt.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	evs, err := turn(t, bufio.NewReader(f))
	if err != nil {
		t.Fatal(err)
	}
	e, ok := evs[len(evs)-1].(event.Error)
	if !ok || e.Kind != event.ErrInterrupted {
		t.Fatalf("last %#v", evs[len(evs)-1])
	}
	if textOf(evs) == "" {
		t.Error("partial text before the interrupt should be kept")
	}
}

func TestParseTurnTruncated(t *testing.T) {
	data, err := os.ReadFile("testdata/warm_two_turns.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(data), "\n")
	cut := 0
	for i, l := range lines {
		if strings.Contains(l, `"type":"result"`) {
			cut = i
			break
		}
	}
	if cut == 0 {
		t.Fatal("no result line")
	}
	evs, err := turn(t, bufio.NewReader(strings.NewReader(strings.Join(lines[:cut], ""))))
	if !errors.Is(err, io.EOF) {
		t.Errorf("err %v", err)
	}
	for _, e := range evs {
		switch e.(type) {
		case event.Done, event.Error:
			t.Errorf("terminal event on truncated stream: %#v", e)
		}
	}
	if textOf(evs) != "Got it: plum." {
		t.Errorf("text %q", textOf(evs))
	}
}

// A model value starting with "-" must not be taken as a flag.
func TestModelIsOneArgv(t *testing.T) {
	got, err := New().WarmCommand(backend.Request{Mode: "manual", SessionID: sid, Model: "--dangerously-skip-permissions"})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range got.Argv {
		if a == "--dangerously-skip-permissions" {
			t.Fatalf("model became a flag: %v", got.Argv)
		}
	}
}

func TestParseControlResponse(t *testing.T) {
	f, err := os.Open("testdata/warm_setmode_error.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	type res struct {
		id, errMsg string
		ok, ctl    bool
	}
	var got []res
	b := New()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		id, ok, msg, ctl := b.ParseControlResponse(sc.Bytes())
		got = append(got, res{id, msg, ok, ctl})
	}
	want := []res{
		{},
		{"x", "Cannot set permission mode to bypassPermissions because the session was not launched with --dangerously-skip-permissions (bypass_not_launched)", false, true},
		{"y", "Cannot set permission mode: must be one of acceptEdits, auto, bypassPermissions, default, dontAsk, plan (invalid_mode)", false, true},
		{"z", "", true, true},
		{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	for _, l := range []string{"", "not json", `{"type":"control_response"}`, `{"type":"control_response","response":{"subtype":"weird","request_id":"q"}}`} {
		id, ok, msg, ctl := b.ParseControlResponse([]byte(l))
		if ok {
			t.Errorf("%q: ok (id %q msg %q ctl %v)", l, id, msg, ctl)
		}
	}
	if _, ok, msg, ctl := b.ParseControlResponse([]byte(`{"type":"control_response","response":{"subtype":"error","request_id":"q"}}`)); ok || !ctl || msg == "" {
		t.Errorf("error without message: ok=%v ctl=%v msg=%q", ok, ctl, msg)
	}
}
