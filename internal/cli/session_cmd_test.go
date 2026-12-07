package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/session"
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
			case "XDG_STATE_HOME", "LOCALAPPDATA": // the state root: XDG on Unix, LOCALAPPDATA on Windows
				return s.state
			case "USERPROFILE":
				return s.home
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

// folderScope switches the env's config to session.scope = "folder".
func (s *sessEnv) folderScope(t *testing.T) {
	t.Helper()
	cfg := s.env.Getenv("CLI_AGENT_CONFIG")
	if err := os.WriteFile(cfg, []byte("[session]\nscope = \"folder\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSessionShowsScopeKeyAndNoID(t *testing.T) {
	s := newSessEnv(t)
	want := "scope: main\nkey: main-claude\nid: (none)\n"
	if rc := s.run("session"); rc != 0 || s.out.String() != want {
		t.Fatalf("rc=%d out=%q err=%q", rc, s.out.String(), s.err.String())
	}
}

func TestSessionPrintsIDDefaultBackend(t *testing.T) {
	s := newSessEnv(t)
	s.store().Put(session.MainKey("claude"), "abc-123")
	if rc := s.run("session"); rc != 0 || s.out.String() != "scope: main\nkey: main-claude\nid: abc-123\n" {
		t.Fatalf("rc=%d out=%q err=%q", rc, s.out.String(), s.err.String())
	}
	if rc := s.run("session", "--backend", "codex"); rc != 0 || !strings.HasSuffix(s.out.String(), "key: main-codex\nid: (none)\n") {
		t.Fatalf("codex: rc=%d out=%q", rc, s.out.String())
	}
}

func TestSessionFolderScope(t *testing.T) {
	s := newSessEnv(t)
	s.folderScope(t)
	k := session.Key(s.cwd, "claude")
	s.store().Put(k, "abc-123")
	want := "scope: folder " + filepath.Join("~", "proj") + "\nkey: " + k + "\nid: abc-123\n"
	if rc := s.run("session"); rc != 0 || s.out.String() != want {
		t.Fatalf("rc=%d out=%q want %q err=%q", rc, s.out.String(), want, s.err.String())
	}
}

// In main scope reset forgets the main conversation, from any folder, and
// leaves the per-folder ones on disk.
func TestResetMainScope(t *testing.T) {
	s := newSessEnv(t)
	folderKey := session.Key(s.cwd, "claude")
	s.store().Put(folderKey, "old-folder")
	s.store().Put(session.MainKey("claude"), "abc")
	s.cwd = s.home // another folder
	if rc := s.run("reset"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, s.err.String())
	}
	if got := strings.TrimSpace(s.out.String()); got != "✦ new conversation (main session, every shell)" {
		t.Fatalf("out=%q", got)
	}
	if _, ok, _ := s.store().Get(session.MainKey("claude")); ok {
		t.Fatal("not deleted")
	}
	if id, _, _ := s.store().Get(folderKey); id != "old-folder" {
		t.Fatalf("folder conversation touched: %q", id)
	}
}

func TestResetDeletesAndPrintsTilde(t *testing.T) {
	s := newSessEnv(t)
	s.folderScope(t)
	k := session.Key(s.cwd, "claude")
	s.store().Put(k, "abc")
	if rc := s.run("reset"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, s.err.String())
	}
	if got := strings.TrimSpace(s.out.String()); got != "✦ new conversation for "+filepath.Join("~", "proj") {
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

func TestInvalidBackendExits2(t *testing.T) {
	for _, cmd := range []string{"session", "reset"} {
		s := newSessEnv(t)
		for _, b := range []string{"../x", "A", "a/b", "-x"} {
			if rc := s.run(cmd, "--backend", b); rc != 2 {
				t.Errorf("%s --backend %q: rc=%d", cmd, b, rc)
			}
			if !strings.Contains(s.err.String(), "invalid backend") {
				t.Errorf("%s %q: stderr=%q", cmd, b, s.err.String())
			}
		}
	}
}

func TestInvalidDefaultBackendExits2(t *testing.T) {
	s := newSessEnv(t)
	cfg := filepath.Join(s.home, "bad.toml")
	os.WriteFile(cfg, []byte("default_backend = \"../evil\"\n"), 0o644)
	getenv := s.env.Getenv
	s.env.Getenv = func(k string) string {
		if k == "CLI_AGENT_CONFIG" {
			return cfg
		}
		return getenv(k)
	}
	for _, cmd := range []string{"session", "reset"} {
		if rc := s.run(cmd); rc != 2 {
			t.Errorf("%s: rc=%d err=%q", cmd, rc, s.err.String())
		}
		if !strings.Contains(s.err.String(), "invalid backend") {
			t.Errorf("%s: stderr=%q", cmd, s.err.String())
		}
	}
}

func TestResetBusy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("lock is a stub on windows")
	}
	old := resetLockTimeout
	resetLockTimeout = 100 * time.Millisecond
	defer func() { resetLockTimeout = old }()
	s := newSessEnv(t)
	k := session.MainKey("claude")
	s.store().Put(k, "abc")
	unlock, err := s.store().Lock(context.Background(), k, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if rc := s.run("reset"); rc != 1 || !strings.Contains(s.err.String(), "conversation busy in another shell") {
		t.Fatalf("rc=%d err=%q", rc, s.err.String())
	}
	if _, ok, _ := s.store().Get(k); !ok {
		t.Fatal("entry deleted while busy")
	}
	unlock()
	if rc := s.run("reset"); rc != 0 {
		t.Fatalf("after unlock rc=%d err=%q", rc, s.err.String())
	}
}

func TestResetTimeoutDefault(t *testing.T) {
	if resetLockTimeout != 0 {
		t.Fatalf("resetLockTimeout=%v", resetLockTimeout)
	}
}

func TestTildeHomeResolvesSymlinkedHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinked home is a Unix scenario (symlinks need privileges on Windows)")
	}
	real := t.TempDir()
	real, _ = filepath.EvalSymlinks(real)
	os.Mkdir(filepath.Join(real, "proj"), 0o755)
	link := filepath.Join(t.TempDir(), "homelink")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	// folder is physical; $HOME is a symlink to it
	if got := tildeHome(filepath.Join(real, "proj"), link); got != "~/proj" {
		t.Fatalf("got %q", got)
	}
	if got := tildeHome(real, link+"/"); got != "~" {
		t.Fatalf("got %q", got)
	}
	if got := tildeHome("/elsewhere", link); got != "/elsewhere" {
		t.Fatalf("got %q", got)
	}
}
