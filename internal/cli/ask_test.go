//go:build !windows

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/session"
)

// TestMain lets the test binary double as the fake `claude`: when
// CLI_AGENT_FAKE_BACKEND is set it logs its argv/stdin, replays a fixture and
// exits instead of running tests.
func TestMain(m *testing.M) {
	if os.Getenv("CLI_AGENT_TEST_RUN_CLI") != "" {
		// runs the real command line (used where a signal must hit a
		// separate process); children are fake backends, not this again
		os.Unsetenv("CLI_AGENT_TEST_RUN_CLI")
		os.Exit(NewRoot(testBinVersion()).Run(os.Args[1:], Env{Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv}))
	}
	if len(os.Args) >= 3 && os.Args[1] == "daemon" && os.Args[2] == "--serve" {
		// the auto-spawned daemon: this binary re-executed as cli-agent
		os.Exit(NewRoot(testBinVersion()).Run(os.Args[1:], Env{Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv}))
	}
	if os.Getenv("CLI_AGENT_FAKE_WARM") != "" && slices.Contains(os.Args, "--input-format") {
		wFakeWarm()
		return
	}
	if os.Getenv("CLI_AGENT_FAKE_BACKEND") != "" || os.Getenv("CLI_AGENT_FAKE_WARM") != "" {
		// a cold run (in a warm test: the cold path of a mixed test)
		fakeBackend()
		return
	}
	os.Exit(m.Run())
}

type fakeCall struct {
	Argv   []string `json:"argv"`
	Stdin  string   `json:"stdin"`
	Cwd    string   `json:"cwd"`     // the backend's working folder
	InTurn string   `json:"in_turn"` // its $CLI_AGENT_IN_TURN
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
		cwd, _ := os.Getwd()
		line, _ := json.Marshal(fakeCall{Argv: os.Args, Stdin: stdin, Cwd: cwd, InTurn: os.Getenv("CLI_AGENT_IN_TURN")})
		f, _ := os.OpenFile(lf, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		f.Write(append(line, '\n'))
		f.Close()
	}
	if s := nth(os.Getenv("FAKE_STDERR"), n); s != "" { // per call, like FAKE_EXITS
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
	if pf := os.Getenv("FAKE_PID"); pf != "" {
		os.WriteFile(pf, []byte(strconv.Itoa(os.Getpid())), 0o644)
	}
	if os.Getenv("FAKE_IGNORE_INT") != "" {
		signal.Ignore(syscall.SIGINT)
	}
	if pf := os.Getenv("FAKE_BG_SLEEPER"); pf != "" {
		// a grandchild that keeps our stdout and stderr open after we exit
		bg := exec.Command("/bin/sleep", "30")
		bg.Stdout, bg.Stderr = os.Stdout, os.Stderr
		if err := bg.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(98)
		}
		os.WriteFile(pf, []byte(strconv.Itoa(bg.Process.Pid)), 0o644)
	}
	if rf := os.Getenv("FAKE_READY"); rf != "" {
		os.WriteFile(rf, []byte("1"), 0o644)
	}
	if rel := os.Getenv("FAKE_RELEASE"); rel != "" {
		// a held turn (see holdTurns): only ends once the file exists
		for {
			if _, err := os.Stat(rel); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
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

// fixDir is absolute: in main scope the cold fake runs in $HOME.
var fixDir = func() string { d, _ := filepath.Abs("../backend/claude/testdata"); return d + "/" }()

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
		switch k {
		case "CLI_AGENT_CONFIG":
			return a.cfg
		case "CLI_AGENT_NO_DAEMON":
			return "1" // these tests exercise the cold path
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

// key is the conversation's key in the default (main) scope.
func (a *askEnv) key() string { return session.MainKey("claude") }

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
	// the stream reports its own id (text.jsonl init); that one is stored
	if got, ok, _ := a.store().Get(a.key()); !ok || got != reportedID {
		t.Fatalf("stored %q ok=%v want reported %q", got, ok, reportedID)
	}
	if a.out.Len() == 0 {
		t.Fatal("nothing rendered")
	}
	if rc := a.run("ask", "--mode", "manual", "--", "again"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, a.err.String())
	}
	c = a.calls(t)
	if len(c) != 2 || argAfter(c[1].Argv, "--resume") != reportedID {
		t.Fatalf("second call should resume %s: %v", reportedID, c)
	}
}

const reportedID = "8cacf842-1565-4067-b0bb-e76415f96dc4" // session_id in testdata/text.jsonl

func TestAskFallsBackToPresetIDWhenStreamReportsNone(t *testing.T) {
	a := newAskEnv(t)
	fx := filepath.Join(t.TempDir(), "noinit.jsonl")
	os.WriteFile(fx, []byte(`{"type":"result","subtype":"success","is_error":false,"result":"ok"}`+"\n"), 0o644)
	t.Setenv("FAKE_FIXTURES", fx)
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	id := argAfter(a.calls(t)[0].Argv, "--session-id")
	if got, ok, _ := a.store().Get(a.key()); !ok || got != id {
		t.Fatalf("stored %q ok=%v want preset %q", got, ok, id)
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
	if got != reportedID { // the new session's id as the stream reported it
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
	_, in, _ = strings.Cut(in, "\n") // the location line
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

// --- message on stdin, last command via env (keeps them out of argv / ps)

func TestAskStdinMessage(t *testing.T) {
	a := newAskEnv(t)
	a.env.Stdin = strings.NewReader("line one\nline two\n\n")
	if rc := a.run("ask", "--stdin", "--mode", "manual"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	c := a.calls(t)[0]
	if !strings.Contains(c.Stdin, "line one\nline two\n") || strings.HasSuffix(c.Stdin, "\n\n\n") {
		t.Fatalf("stdin=%q", c.Stdin)
	}
}

func TestAskStdinTrimsOneTrailingNewline(t *testing.T) {
	a := newAskEnv(t)
	a.env.Stdin = strings.NewReader("hi there\r\n")
	os.WriteFile(a.cfg, []byte("[context]\nenabled = false\n"), 0o644)
	if rc := a.run("ask", "--stdin"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if _, got, _ := strings.Cut(a.calls(t)[0].Stdin, "\n"); got != "hi there" { // after the location line
		t.Fatalf("stdin=%q", got)
	}
}

func TestAskStdinAndPositionalIsUsageError(t *testing.T) {
	a := newAskEnv(t)
	a.env.Stdin = strings.NewReader("x\n")
	if rc := a.run("ask", "--stdin", "--", "also this"); rc != 2 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if len(a.calls(t)) != 0 {
		t.Fatal("backend was run")
	}
}

func TestAskStdinEmptyIsUsageError(t *testing.T) {
	a := newAskEnv(t)
	a.env.Stdin = strings.NewReader("\n")
	if rc := a.run("ask", "--stdin"); rc != 2 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
}

func (a *askEnv) setEnv(kv map[string]string) {
	base := a.env.Getenv
	a.env.Getenv = func(k string) string {
		if v, ok := kv[k]; ok {
			return v
		}
		return base(k)
	}
}

func TestAskLastCmdFromEnv(t *testing.T) {
	a := newAskEnv(t)
	a.setEnv(map[string]string{"CLI_AGENT_LAST_CMD": "ls /nope", "CLI_AGENT_LAST_EXIT": "2"})
	if rc := a.run("ask", "--", "why?"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if in := a.calls(t)[0].Stdin; !strings.Contains(in, "$ ls /nope  (exit 2)") {
		t.Fatalf("stdin=%q", in)
	}
}

func TestAskFlagsBeatEnv(t *testing.T) {
	a := newAskEnv(t)
	a.setEnv(map[string]string{"CLI_AGENT_LAST_CMD": "from env", "CLI_AGENT_LAST_EXIT": "9"})
	if rc := a.run("ask", "--last-cmd", "from flag", "--last-exit", "3", "--", "why?"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if in := a.calls(t)[0].Stdin; !strings.Contains(in, "$ from flag  (exit 3)") || strings.Contains(in, "from env") {
		t.Fatalf("stdin=%q", in)
	}
}

func TestAskBadEnvExitIsUsageError(t *testing.T) {
	a := newAskEnv(t)
	a.setEnv(map[string]string{"CLI_AGENT_LAST_CMD": "x", "CLI_AGENT_LAST_EXIT": "abc"})
	if rc := a.run("ask", "--", "hi"); rc != 2 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
}

func TestAskUsageMentionsStdinAndEnv(t *testing.T) {
	a := newAskEnv(t)
	a.run("ask")
	for _, w := range []string{"--stdin", "CLI_AGENT_LAST_CMD", "CLI_AGENT_LAST_EXIT"} {
		if !strings.Contains(a.err.String(), w) {
			t.Errorf("usage lacks %s: %q", w, a.err.String())
		}
	}
}

// --- tmux context

func (a *askEnv) fakeTmux(t *testing.T, script string) {
	t.Helper()
	bin := filepath.Dir(mustLook(t, "claude"))
	os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\n"+script+"\n"), 0o755)
}

func mustLook(t *testing.T, name string) string {
	p, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAskTmuxContextTimesOut(t *testing.T) {
	a := newAskEnv(t)
	a.fakeTmux(t, "exec /bin/sleep 10")
	a.setEnv(map[string]string{"TMUX": "x"})
	start := time.Now()
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("took %v; tmux capture should be limited to 1s", d)
	}
}

func TestAskTmuxContextDropsTypedLineAndUsesPane(t *testing.T) {
	a := newAskEnv(t)
	argLog := filepath.Join(t.TempDir(), "tmuxargs")
	a.fakeTmux(t, `echo "$@" > `+argLog+`; printf 'earlier output\n$ ai what now\n'`)
	a.setEnv(map[string]string{"TMUX": "x", "TMUX_PANE": "%4"})
	if rc := a.run("ask", "--", "what now"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	in := a.calls(t)[0].Stdin
	if !strings.Contains(in, "earlier output") || strings.Count(in, "what now") != 1 {
		t.Fatalf("stdin=%q", in)
	}
	if b, _ := os.ReadFile(argLog); !strings.Contains(string(b), "-t %4") {
		t.Fatalf("tmux args=%q", b)
	}
}

// --- backends with a broken config

func TestBackendsListsDespiteBrokenConfig(t *testing.T) {
	s := newSessEnv(t)
	cfg := filepath.Join(s.home, "bad.toml")
	os.WriteFile(cfg, []byte("this is = = not toml\n"), 0o644)
	base := s.env.Getenv
	s.env.Getenv = func(k string) string {
		if k == "CLI_AGENT_CONFIG" {
			return cfg
		}
		return base(k)
	}
	rc := s.run("backends")
	if rc != 0 || !strings.Contains(s.out.String(), "claude") || !strings.Contains(s.err.String(), "bad.toml") {
		t.Fatalf("rc=%d out=%q err=%q", rc, s.out.String(), s.err.String())
	}
}

// --- live status line

func TestAskNoStatusWhenNotTTY(t *testing.T) {
	a := newAskEnv(t)
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if got := a.out.String(); got != "hello from claude\n" {
		t.Fatalf("got %q", got)
	}
}

func TestAskStatusLineWhenTTY(t *testing.T) {
	a := newAskEnv(t)
	a.env.ForceTTY = true
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	got := a.out.String()
	ci, ki, hi := strings.Index(got, "connecting"), strings.LastIndex(got, "\r\x1b[2K"), strings.Index(got, "hello from claude")
	if ci < 0 || ki < ci || hi < ki {
		t.Fatalf("want connecting, then a clear, then the reply: %q", got)
	}
	// the fixture's turn wrote more cache than it read, so the dim
	// cold-cache note follows the reply
	if !strings.HasSuffix(got, "hello from claude\n\x1b[2m(cold cache: this reply built the prompt cache, so it was slower)\x1b[0m\n") {
		t.Fatalf("got %q", got)
	}
}

func TestAskStatusOffByEnvOrNoColor(t *testing.T) {
	for _, kv := range []map[string]string{{"CLI_AGENT_NO_STATUS": "1"}, {"NO_COLOR": "1"}} {
		a := newAskEnv(t)
		a.env.ForceTTY = true
		a.setEnv(kv)
		if rc := a.run("ask", "--", "hi"); rc != 0 {
			t.Fatalf("rc=%d", rc)
		}
		if got := a.out.String(); strings.Contains(got, "connecting") || strings.Contains(got, "\r") {
			t.Errorf("%v: status drawn: %q", kv, got)
		}
	}
}
