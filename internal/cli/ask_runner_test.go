//go:build !windows

package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
)

// runnerBackend has no one-shot command: its cold path is Run.
type runnerBackend struct {
	reqs *[]backend.Request
	evs  []event.Event
}

func (runnerBackend) Name() string   { return "runnerbe" }
func (runnerBackend) Binary() string { return "claude" } // any binary on the test PATH
func (runnerBackend) Modes() []backend.Mode {
	return []backend.Mode{{Name: "default"}}
}
func (runnerBackend) SessionStyle() backend.SessionStyle { return backend.Preset }
func (runnerBackend) Command(backend.Request) (backend.Invocation, error) {
	return backend.Invocation{}, errors.New("no one-shot command")
}
func (runnerBackend) Parse(io.Reader, chan<- event.Event) error { return nil }
func (runnerBackend) LoginHint() string                         { return "" }
func (runnerBackend) InstallHint() string                       { return "" }
func (runnerBackend) ModeChangeOnResume() bool                  { return true }
func (runnerBackend) ValidSessionID(string) bool                { return true }

func (b runnerBackend) Run(_ context.Context, req backend.Request) (<-chan event.Event, error) {
	*b.reqs = append(*b.reqs, req)
	ch := make(chan event.Event, len(b.evs))
	for _, e := range b.evs {
		ch <- e
	}
	close(ch)
	return ch, nil
}

func TestColdPathUsesRunner(t *testing.T) {
	a := newAskEnv(t)
	var reqs []backend.Request
	backend.Register(runnerBackend{reqs: &reqs, evs: []event.Event{
		event.Session{ID: "sess-r1"}, event.Text{S: "hello from runner"}, event.Done{},
	}})
	t.Cleanup(func() { backend.Unregister("runnerbe") })

	if rc := a.run("ask", "--backend", "runnerbe", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d out=%q err=%q", rc, a.out.String(), a.err.String())
	}
	if !strings.Contains(a.out.String(), "hello from runner") {
		t.Fatalf("not rendered: %q", a.out.String())
	}
	if len(reqs) != 1 || !strings.Contains(reqs[0].Prompt, "hi") || reqs[0].Resume {
		t.Fatalf("requests: %+v", reqs)
	}
	// the session id it reported is remembered: the next ask resumes it
	a.out.Reset()
	if rc := a.run("ask", "--backend", "runnerbe", "--", "again"); rc != 0 {
		t.Fatalf("second rc=%d err=%q", rc, a.err.String())
	}
	if len(reqs) != 2 || !reqs[1].Resume || reqs[1].SessionID != "sess-r1" {
		t.Fatalf("second request: %+v", reqs)
	}
}

func TestRunnerErrorEventExits1(t *testing.T) {
	a := newAskEnv(t)
	var reqs []backend.Request
	backend.Register(runnerBackend{reqs: &reqs, evs: []event.Event{event.Error{Msg: "boom"}}})
	t.Cleanup(func() { backend.Unregister("runnerbe") })
	if rc := a.run("ask", "--backend", "runnerbe", "--", "hi"); rc != exitBackendErr {
		t.Fatalf("rc=%d out=%q", rc, a.out.String())
	}
	if !strings.Contains(a.out.String(), "boom") {
		t.Fatalf("error not shown: %q", a.out.String())
	}
}
