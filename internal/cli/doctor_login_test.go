//go:build !windows

package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
)

// loginBackend is a registered fake with a LoginChecker.
type loginBackend struct {
	state backend.LoginState
}

func (loginBackend) Name() string                       { return "fakelogin" }
func (loginBackend) Binary() string                     { return "fakelogin-bin" }
func (loginBackend) Modes() []backend.Mode              { return []backend.Mode{{Name: "m"}} }
func (loginBackend) SessionStyle() backend.SessionStyle { return backend.Preset }
func (loginBackend) Command(backend.Request) (backend.Invocation, error) {
	return backend.Invocation{}, nil
}
func (loginBackend) Parse(r io.Reader, out chan<- event.Event) error {
	return nil
}
func (loginBackend) LoginHint() string          { return "fakelogin login" }
func (loginBackend) InstallHint() string        { return "install fakelogin" }
func (loginBackend) ModeChangeOnResume() bool   { return false }
func (loginBackend) ValidSessionID(string) bool { return true }
func (b loginBackend) CheckLogin(context.Context, []string) (backend.LoginStatus, error) {
	return backend.LoginStatus{State: b.state, Detail: "logged out"}, nil
}

func TestDoctorLoginLoggedOutFails(t *testing.T) {
	a := newAskEnv(t)
	backend.Register(loginBackend{state: backend.LoggedOut})
	defer backend.Unregister("fakelogin")
	a.env.LookPath = func(name string) (string, error) {
		if name == "fakelogin-bin" {
			return "/bin/fakelogin-bin", nil
		}
		return "", os.ErrNotExist
	}
	if rc := a.run("doctor", "--login"); rc != 1 {
		t.Fatalf("rc=%d\n%s", rc, a.out.String())
	}
	out := a.out.String()
	for _, want := range []string{"FAIL  login: fakelogin", "-> fakelogin login", "skip  login: claude"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestDoctorWithoutLoginFlagHasNoLoginLines(t *testing.T) {
	a := newAskEnv(t)
	a.run("doctor")
	if strings.Contains(a.out.String(), "login:") {
		t.Fatalf("\n%s", a.out.String())
	}
}

func TestDoctorUsage(t *testing.T) {
	a := newAskEnv(t)
	if rc := a.run("doctor", "--nope"); rc != 2 {
		t.Fatalf("rc=%d", rc)
	}
}

// pongStream is text.jsonl with the reply replaced.
func pongStream(t *testing.T, reply string) string {
	t.Helper()
	b, err := os.ReadFile(fixDir + "text.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "pong.jsonl")
	if err := os.WriteFile(p, []byte(strings.ReplaceAll(string(b), "hello from claude", reply)), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDoctorFullPassesAndLeavesTheConversationAlone(t *testing.T) {
	a := newAskEnv(t)
	t.Setenv("FAKE_FIXTURES", pongStream(t, "pong"))
	if err := a.store().Put(a.key(), "11111111-1111-4111-8111-111111111111"); err != nil {
		t.Fatal(err)
	}
	rc := a.run("doctor", "--full")
	out := a.out.String()
	if rc != 0 || !strings.Contains(out, "PASS  real turn") || !strings.Contains(out, "uses a little quota") {
		t.Fatalf("rc=%d\n%s\n%s", rc, out, a.err.String())
	}
	var c []fakeCall // the turns (the login check also runs the fake, as `claude auth status`)
	for _, call := range a.calls(t) {
		if len(call.Argv) < 2 || call.Argv[1] != "auth" {
			c = append(c, call)
		}
	}
	if len(c) != 1 {
		t.Fatalf("calls: %v", c)
	}
	if !strings.Contains(c[0].Stdin, "Reply with exactly the word: pong") {
		t.Errorf("stdin %q", c[0].Stdin)
	}
	if argAfter(c[0].Argv, "--resume") != "" {
		t.Errorf("resumed the user's conversation: %v", c[0].Argv)
	}
	// the folder's stored conversation is untouched, and nothing else was stored
	if id, ok, _ := a.store().Get(a.key()); !ok || id != "11111111-1111-4111-8111-111111111111" {
		t.Errorf("stored id changed: %q %v", id, ok)
	}
	ents, _ := os.ReadDir(a.store().Dir)
	if len(ents) != 1 {
		t.Errorf("session store has %d entries, want 1", len(ents))
	}
}

func TestDoctorFullFailsOnAnotherReply(t *testing.T) {
	a := newAskEnv(t)
	t.Setenv("FAKE_FIXTURES", pongStream(t, "hello"))
	rc := a.run("doctor", "--full")
	if rc != 1 || !strings.Contains(a.out.String(), "FAIL  real turn") {
		t.Fatalf("rc=%d\n%s", rc, a.out.String())
	}
}

func TestDoctorFullImpliesLogin(t *testing.T) {
	a := newAskEnv(t)
	t.Setenv("FAKE_FIXTURES", pongStream(t, "pong"))
	a.run("doctor", "--full")
	if !strings.Contains(a.out.String(), "login: claude") {
		t.Fatalf("\n%s", a.out.String())
	}
}
