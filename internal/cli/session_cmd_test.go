package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cli-agent/cli-agent/internal/session"
)

type sessEnv struct {
	home, cwd, state string
	out, err         bytes.Buffer
	env              Env
}

func newSessEnv(t *testing.T) *sessEnv {
	t.Helper()
	s := &sessEnv{home: t.TempDir(), state: t.TempDir()}
	s.cwd = filepath.Join(s.home, "proj")
	os.Mkdir(s.cwd, 0o755)
	s.cwd, _ = filepath.EvalSymlinks(s.cwd)
	s.home, _ = filepath.EvalSymlinks(s.home)
	s.env = Env{Stdout: &s.out, Stderr: &s.err,
		Getwd: func() (string, error) { return s.cwd, nil },
		Getenv: func(k string) string {
			switch k {
			case "HOME":
				return s.home
			case "XDG_STATE_HOME":
				return s.state
			case "CLI_AGENT_CONFIG":
				return filepath.Join(s.home, "nocfg.toml")
			}
			return ""
		}}
	return s
}

func (s *sessEnv) run(args ...string) int {
	s.out.Reset()
	s.err.Reset()
	return NewRoot("dev").Run(args, s.env)
}

func (s *sessEnv) store() *session.Store {
	return session.New(filepath.Join(s.state, "cli-agent", "sessions"))
}

func TestSessionPrintsNothingWhenNone(t *testing.T) {
	s := newSessEnv(t)
	if rc := s.run("session"); rc != 0 || s.out.String() != "" {
		t.Fatalf("rc=%d out=%q err=%q", rc, s.out.String(), s.err.String())
	}
}

func TestSessionPrintsIDDefaultBackend(t *testing.T) {
	s := newSessEnv(t)
	s.store().Put(session.Key(s.cwd, "claude"), "abc-123")
	if rc := s.run("session"); rc != 0 || s.out.String() != "abc-123\n" {
		t.Fatalf("rc=%d out=%q err=%q", rc, s.out.String(), s.err.String())
	}
	if rc := s.run("session", "--backend", "codex"); rc != 0 || s.out.String() != "" {
		t.Fatalf("codex: rc=%d out=%q", rc, s.out.String())
	}
}

func TestResetDeletesAndPrintsTilde(t *testing.T) {
	s := newSessEnv(t)
	k := session.Key(s.cwd, "claude")
	s.store().Put(k, "abc")
	if rc := s.run("reset"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, s.err.String())
	}
	if got := strings.TrimSpace(s.out.String()); got != "✦ new conversation for ~/proj" {
		t.Fatalf("out=%q", got)
	}
	if _, ok, _ := s.store().Get(k); ok {
		t.Fatal("not deleted")
	}
	if rc := s.run("reset"); rc != 0 { // idempotent
		t.Fatalf("second reset rc=%d", rc)
	}
}

func TestSessionBadFlag(t *testing.T) {
	s := newSessEnv(t)
	if rc := s.run("session", "--nope"); rc != 2 {
		t.Fatalf("rc=%d", rc)
	}
}
