package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cli-agent/cli-agent/internal/session"
)

// TestMain lets the test binary double as the fake `claude`: when
// CLI_AGENT_FAKE_BACKEND is set it logs its argv/stdin, replays a fixture and
// exits instead of running tests.
func TestMain(m *testing.M) {
	if os.Getenv("CLI_AGENT_FAKE_BACKEND") != "" {
		fakeBackend()
		return
	}
	os.Exit(m.Run())
}

type fakeCall struct {
	Argv  []string `json:"argv"`
	Stdin string   `json:"stdin"`
}

// nth returns the n-th comma separated item of list (the last one repeats).
func nth(list string, n int) string {
	items := strings.Split(list, ",")
	if n >= len(items) {
		n = len(items) - 1
	}
	return items[n]
}

func fakeBackend() {
	stdin, _ := readAll(os.Stdin)
	n := 0
	if cf := os.Getenv("FAKE_COUNTER"); cf != "" {
		b, _ := os.ReadFile(cf)
		n, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		os.WriteFile(cf, []byte(strconv.Itoa(n+1)), 0o644)
	}
	if lf := os.Getenv("FAKE_LOG"); lf != "" {
		line, _ := json.Marshal(fakeCall{Argv: os.Args, Stdin: stdin})
		f, _ := os.OpenFile(lf, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		f.Write(append(line, '\n'))
		f.Close()
	}
	if s := os.Getenv("FAKE_STDERR"); s != "" {
		fmt.Fprint(os.Stderr, s)
	}
	if fx := nth(os.Getenv("FAKE_FIXTURES"), n); fx != "" && fx != "-" {
		b, err := os.ReadFile(fx)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(99)
		}
		os.Stdout.Write(b)
	}
	if d := os.Getenv("FAKE_SLEEP"); d != "" {
		dur, _ := time.ParseDuration(d)
		time.Sleep(dur)
	}
	code, _ := strconv.Atoi(nth(os.Getenv("FAKE_EXITS"), n))
	os.Exit(code)
}

func readAll(f *os.File) (string, error) {
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := f.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			return sb.String(), err
		}
	}
}

const fixDir = "../backend/claude/testdata/"

type askEnv struct {
	*sessEnv
	log, counter, cfg string
	sigs              chan os.Signal
}

func newAskEnv(t *testing.T) *askEnv {
	t.Helper()
	a := &askEnv{sessEnv: newSessEnv(t)}
	bin := t.TempDir()
	if err := os.Symlink(os.Args[0], filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("CLI_AGENT_FAKE_BACKEND", "1")
	a.log = filepath.Join(t.TempDir(), "log")
	a.counter = filepath.Join(t.TempDir(), "n")
	t.Setenv("FAKE_LOG", a.log)
	t.Setenv("FAKE_COUNTER", a.counter)
	t.Setenv("FAKE_EXITS", "0")
	t.Setenv("FAKE_FIXTURES", fixDir+"text.jsonl")
	a.cfg = filepath.Join(a.home, "cfg.toml")
	a.sigs = make(chan os.Signal, 2)
	a.env.Signals = a.sigs
	a.env.LockTimeout = 100 * time.Millisecond
	base := a.env.Getenv
	a.env.Getenv = func(k string) string {
		if k == "CLI_AGENT_CONFIG" {
			return a.cfg
		}
		return base(k)
	}
	return a
}

func (a *askEnv) calls(t *testing.T) []fakeCall {
	t.Helper()
	b, _ := os.ReadFile(a.log)
	var out []fakeCall
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l == "" {
			continue
		}
		var c fakeCall
		if err := json.Unmarshal([]byte(l), &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func (a *askEnv) key() string { return session.Key(a.cwd, "claude") }

func argAfter(argv []string, flag string) string {
	for i, s := range argv {
		if s == flag && i+1 < len(argv) {
			return argv[i+1]
		}
	}
	return ""
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestAskPresetsIDThenResumes(t *testing.T) {
	a := newAskEnv(t)
	if rc := a.run("ask", "--mode", "manual", "--", "hello", "there"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, a.err.String())
	}
	c := a.calls(t)
	id := argAfter(c[0].Argv, "--session-id")
	if !uuidRe.MatchString(id) {
		t.Fatalf("argv lacks uuid --session-id: %v", c[0].Argv)
	}
	if !strings.Contains(c[0].Stdin, "hello there") {
		t.Fatalf("stdin=%q", c[0].Stdin)
	}
	for _, s := range c[0].Argv {
		if strings.Contains(s, "hello there") {
			t.Fatalf("prompt leaked into argv: %v", c[0].Argv)
		}
	}
	if got, ok, _ := a.store().Get(a.key()); !ok || got != id {
		t.Fatalf("stored %q ok=%v want %q", got, ok, id)
	}
	if a.out.Len() == 0 {
		t.Fatal("nothing rendered")
	}
	if rc := a.run("ask", "--mode", "manual", "--", "again"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, a.err.String())
	}
	c = a.calls(t)
	if len(c) != 2 || argAfter(c[1].Argv, "--resume") != id {
		t.Fatalf("second call should resume %s: %v", id, c)
	}
}

func TestAskFailedFirstStoresNothing(t *testing.T) {
	a := newAskEnv(t)
	t.Setenv("FAKE_FIXTURES", "-")
	t.Setenv("FAKE_EXITS", "1")
	if rc := a.run("ask", "--", "hi"); rc != 1 {
		t.Fatalf("rc=%d", rc)
	}
	if _, ok, _ := a.store().Get(a.key()); ok {
		t.Fatal("session stored after failure")
	}
}

func TestAskUnknownSessionRetriesOnce(t *testing.T) {
	a := newAskEnv(t)
	a.store().Put(a.key(), "00000000-0000-4000-8000-000000000000")
	t.Setenv("FAKE_FIXTURES", fixDir+"error.jsonl,"+fixDir+"text.jsonl")
	t.Setenv("FAKE_EXITS", "1,0")
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%s out=%s", rc, a.err.String(), a.out.String())
	}
	c := a.calls(t)
	if len(c) != 2 {
		t.Fatalf("want exactly 2 calls, got %d", len(c))
	}
	if argAfter(c[0].Argv, "--resume") == "" || argAfter(c[1].Argv, "--session-id") == "" {
		t.Fatalf("argv: %v", c)
	}
	all := a.out.String() + a.err.String()
	if !strings.Contains(all, "previous conversation unavailable, starting a new one") {
		t.Fatalf("no notice: %q", all)
	}
	if strings.Contains(all, "No conversation found") {
		t.Fatalf("unknown-session error rendered: %q", all)
	}
	got, _, _ := a.store().Get(a.key())
	if got != argAfter(c[1].Argv, "--session-id") {
		t.Fatalf("stored %q", got)
	}
}

func TestAskUnknownSessionDoesNotLoop(t *testing.T) {
	a := newAskEnv(t)
	a.store().Put(a.key(), "00000000-0000-4000-8000-000000000000")
	t.Setenv("FAKE_FIXTURES", fixDir+"error.jsonl")
	t.Setenv("FAKE_EXITS", "1")
	if rc := a.run("ask", "--", "hi"); rc != 1 {
		t.Fatalf("rc=%d", rc)
	}
	if n := len(a.calls(t)); n != 2 {
		t.Fatalf("calls=%d want 2", n)
	}
}

func TestAskNotLoggedIn(t *testing.T) {
	a := newAskEnv(t)
	fx := filepath.Join(t.TempDir(), "login.jsonl")
	os.WriteFile(fx, []byte(`{"type":"result","subtype":"success","is_error":true,"result":"Invalid API key · Please run /login","session_id":"x"}`+"\n"), 0o644)
	t.Setenv("FAKE_FIXTURES", fx)
	t.Setenv("FAKE_EXITS", "1")
	rc := a.run("ask", "--", "hi")
	if rc != 3 || !strings.Contains(a.out.String(), "run: claude") {
		t.Fatalf("rc=%d out=%q err=%q", rc, a.out.String(), a.err.String())
	}
}

func TestAskBusy(t *testing.T) {
	a := newAskEnv(t)
	unlock, err := a.store().Lock(context.Background(), a.key(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	rc := a.run("ask", "--", "hi")
	if rc != 1 || !strings.Contains(a.err.String(), "conversation busy in another shell") {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
}

func TestAskBackendMissing(t *testing.T) {
	a := newAskEnv(t)
	t.Setenv("PATH", t.TempDir())
	rc := a.run("ask", "--", "hi")
	if rc != 3 || !strings.Contains(a.err.String(), "claude is not installed") {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
}

func TestAskUsageErrorsExit2(t *testing.T) {
	cases := map[string][]string{
		"invalid mode":    {"ask", "--mode", "nope", "--", "hi"},
		"dangerous":       {"ask", "--mode", "bypassPermissions", "--", "hi"},
		"empty message":   {"ask", "--", "  ", ""},
		"no message":      {"ask"},
		"unknown backend": {"ask", "--backend", "nope", "--", "hi"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			a := newAskEnv(t)
			if rc := a.run(args...); rc != 2 {
				t.Fatalf("rc=%d err=%q", rc, a.err.String())
			}
			if a.err.Len() == 0 {
				t.Fatal("no message")
			}
			if len(a.calls(t)) != 0 {
				t.Fatal("backend was run")
			}
		})
	}
}

func TestAskDangerousModeAllowedByConfig(t *testing.T) {
	a := newAskEnv(t)
	os.WriteFile(a.cfg, []byte("allow_dangerous_modes = true\n"), 0o644)
	if rc := a.run("ask", "--mode", "bypassPermissions", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
}

func TestAskDefaultModeFromConfig(t *testing.T) {
	a := newAskEnv(t)
	os.WriteFile(a.cfg, []byte("[default_mode]\nclaude = \"plan\"\n"), 0o644)
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if !strings.Contains(strings.Join(a.calls(t)[0].Argv, " "), "plan") {
		t.Fatalf("argv: %v", a.calls(t)[0].Argv)
	}
}

func TestAskContextIncluded(t *testing.T) {
	a := newAskEnv(t)
	if rc := a.run("ask", "--last-cmd", "ls /nonexistent", "--last-exit", "2", "--", "why?"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	in := a.calls(t)[0].Stdin
	if !strings.HasPrefix(in, "Terminal context") || !strings.Contains(in, "ls /nonexistent") || !strings.Contains(in, "why?") {
		t.Fatalf("stdin=%q", in)
	}
}

func TestAskContextDisabled(t *testing.T) {
	a := newAskEnv(t)
	os.WriteFile(a.cfg, []byte("[context]\nenabled = false\n"), 0o644)
	if rc := a.run("ask", "--last-cmd", "ls /nonexistent", "--last-exit", "2", "--", "why?"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	in := a.calls(t)[0].Stdin
	if strings.Contains(in, "Terminal context") || strings.Contains(in, "nonexistent") {
		t.Fatalf("stdin=%q", in)
	}
}

func TestAskContextRedacted(t *testing.T) {
	a := newAskEnv(t)
	if rc := a.run("ask", "--last-cmd", "export API_TOKEN=abc123", "--last-exit", "0", "--", "hm"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	in := a.calls(t)[0].Stdin
	if strings.Contains(in, "abc123") || !strings.Contains(in, "API_TOKEN") {
		t.Fatalf("stdin=%q", in)
	}
}

func TestAskCrashWithoutResult(t *testing.T) {
	a := newAskEnv(t)
	t.Setenv("FAKE_FIXTURES", "-")
	t.Setenv("FAKE_EXITS", "2")
	t.Setenv("FAKE_STDERR", "boom \x1b[31mred\x1b[0m happened\n")
	rc := a.run("ask", "--", "hi")
	all := a.out.String() + a.err.String()
	if rc != 1 || !strings.Contains(all, "claude exited with status 2") || !strings.Contains(all, "boom red happened") || strings.Contains(all, "\x1b") {
		t.Fatalf("rc=%d out=%q err=%q", rc, a.out.String(), a.err.String())
	}
}

func TestAskCtrlC(t *testing.T) {
	a := newAskEnv(t)
	t.Setenv("FAKE_FIXTURES", "-")
	t.Setenv("FAKE_SLEEP", "30s")
	go func() {
		// wait until the child has started (it logs its argv first)
		for i := 0; i < 500; i++ {
			if b, _ := os.ReadFile(a.log); len(b) > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		a.sigs <- syscall.SIGINT
	}()
	start := time.Now()
	rc := a.run("ask", "--", "hi")
	if rc != 130 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("child not killed")
	}
	id := argAfter(a.calls(t)[0].Argv, "--session-id")
	if got, ok, _ := a.store().Get(a.key()); !ok || got != id {
		t.Fatalf("stored %q ok=%v want %q", got, ok, id)
	}
}
