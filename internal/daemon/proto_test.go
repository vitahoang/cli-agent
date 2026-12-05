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
		event.Usage{CacheRead: 1200, CacheWrite: 34},
		event.Usage{},
		event.Done{},
	}
	for _, e := range cases {
		var buf bytes.Buffer
		ef, err := EncodeEvent(e)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteFrame(&buf, Frame{Event: ef}); err != nil {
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

func TestUsageAndQueuedWireShape(t *testing.T) {
	var buf bytes.Buffer
	ef, _ := EncodeEvent(event.Usage{CacheRead: 5, CacheWrite: 7})
	_ = WriteFrame(&buf, Frame{Event: ef})
	_ = WriteFrame(&buf, Frame{Queued: true})
	_ = WriteFrame(&buf, Frame{Accepted: true, Turn: 9})
	want := `{"event":{"kind":"usage","cache_read":5,"cache_write":7}}` + "\n" + `{"queued":true}` + "\n" + `{"accepted":true,"turn":9}` + "\n"
	if buf.String() != want {
		t.Errorf("got %s want %s", buf.String(), want)
	}
	if Version != 3 {
		t.Errorf("Version = %d", Version)
	}
}

func TestEventWireShape(t *testing.T) {
	var buf bytes.Buffer
	ef, _ := EncodeEvent(event.Error{Msg: "x", Kind: event.ErrInterrupted})
	_ = WriteFrame(&buf, Frame{Event: ef})
	want := `{"event":{"kind":"error","msg":"x","error_kind":"interrupted"}}` + "\n"
	if buf.String() != want {
		t.Errorf("got %s want %s", buf.String(), want)
	}
	buf.Reset()
	_ = WriteFrame(&buf, Frame{End: &End{OK: true, SessionID: "s"}})
	if want := `{"end":{"ok":true,"session_id":"s"}}` + "\n"; buf.String() != want {
		t.Errorf("got %s want %s", buf.String(), want)
	}
	buf.Reset()
	_ = WriteFrame(&buf, Frame{Accepted: true})
	if want := `{"accepted":true}` + "\n"; buf.String() != want {
		t.Errorf("got %s want %s", buf.String(), want)
	}
}

func TestEncodeEventRejectsUnknown(t *testing.T) {
	for _, e := range []event.Event{event.Status{Phase: event.StatusPhase(99)}, event.Error{Msg: "x", Kind: event.ErrKind(99)}} {
		if f, err := EncodeEvent(e); err == nil {
			t.Errorf("%#v: encoded as %+v, want error", e, f)
		}
	}
	if f, err := EncodeEvent(nil); f != nil || err != nil {
		t.Errorf("nil event: %+v %v", f, err)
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
		Resume: true, Cwd: "/tmp", Model: "opus", NoMCP: true, Prompt: "hi\nthere", Env: []string{"A=1", "PATH=/bin"}}
	var buf bytes.Buffer
	if err := WriteRequest(&buf, req); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"v":3`, `"op":"ask"`, `"session_id":"s"`, `"no_mcp":true`, `"resume":true`, `"env":["A=1","PATH=/bin"]`} {
		if !strings.Contains(buf.String(), k) {
			t.Errorf("%s lacks %s", buf.String(), k)
		}
	}
	got, err := ReadRequest(bufio.NewReader(&buf))
	if err != nil || !reflect.DeepEqual(got, req) {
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
