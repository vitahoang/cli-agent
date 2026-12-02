package daemon

import (
	"bufio"
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/event"
)

func TestEventRoundTrip(t *testing.T) {
	cases := []event.Event{
		event.Text{S: "hello\nworld"},
		event.Text{S: ""},
		event.Tool{Name: "Bash", Summary: "ls -la"},
		event.Status{Phase: event.Connecting},
		event.Status{Phase: event.Thinking},
		event.Status{Phase: event.Running, Detail: "Bash"},
		event.Status{Phase: event.Answering},
		event.Denied{Tools: []string{"Write", "Bash", "Write"}},
		event.Error{Msg: "boom"},
		event.Error{Msg: "gone", Kind: event.ErrUnknownSession},
		event.Error{Msg: "login", Kind: event.ErrNotLoggedIn},
		event.Error{Msg: "stop", Kind: event.ErrInterrupted},
		event.Session{ID: "abc"},
		event.Done{},
	}
	for _, e := range cases {
		var buf bytes.Buffer
		if err := WriteFrame(&buf, Frame{Event: EncodeEvent(e)}); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(buf.String(), "\n") || strings.Count(buf.String(), "\n") != 1 {
			t.Fatalf("not one line: %q", buf.String())
		}
		f, err := ReadFrame(bufio.NewReader(&buf))
		if err != nil || f.Event == nil {
			t.Fatalf("%#v: %v %+v", e, err, f)
		}
		got, err := DecodeEvent(*f.Event)
		if err != nil || !reflect.DeepEqual(got, e) {
			t.Errorf("round trip %#v -> %s -> %#v (%v)", e, buf.String(), got, err)
		}
	}
}

func TestEventWireShape(t *testing.T) {
	var buf bytes.Buffer
	_ = WriteFrame(&buf, Frame{Event: EncodeEvent(event.Error{Msg: "x", Kind: event.ErrInterrupted})})
	want := `{"event":{"kind":"error","msg":"x","error_kind":"interrupted"}}` + "\n"
	if buf.String() != want {
		t.Errorf("got %s want %s", buf.String(), want)
	}
	buf.Reset()
	_ = WriteFrame(&buf, Frame{End: &End{OK: true, SessionID: "s"}})
	if want := `{"end":{"ok":true,"session_id":"s"}}` + "\n"; buf.String() != want {
		t.Errorf("got %s want %s", buf.String(), want)
	}
}

func TestDecodeEventRejectsUnknown(t *testing.T) {
	for _, f := range []EventFrame{
		{Kind: "nope"},
		{Kind: "status", Phase: "dancing"},
		{Kind: "error", Msg: "x", ErrKind: "weird"},
	} {
		if _, err := DecodeEvent(f); err == nil {
			t.Errorf("%+v: want error", f)
		}
	}
}

func TestRequestRoundTrip(t *testing.T) {
	req := Request{V: Version, Op: OpAsk, Key: "k", Backend: "claude", Mode: "manual", SessionID: "s",
		Resume: true, Cwd: "/tmp", Model: "opus", NoMCP: true, Prompt: "hi\nthere"}
	var buf bytes.Buffer
	if err := WriteRequest(&buf, req); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"v":1`, `"op":"ask"`, `"session_id":"s"`, `"no_mcp":true`, `"resume":true`} {
		if !strings.Contains(buf.String(), k) {
			t.Errorf("%s lacks %s", buf.String(), k)
		}
	}
	got, err := ReadRequest(bufio.NewReader(&buf))
	if err != nil || got != req {
		t.Errorf("%+v %v", got, err)
	}
}

func TestReadRequestErrors(t *testing.T) {
	for _, in := range []string{"", "not json\n", "{\"op\":\"ask\"}"} {
		if _, err := ReadRequest(bufio.NewReader(strings.NewReader(in))); err == nil {
			t.Errorf("%q: want error", in)
		}
	}
}
