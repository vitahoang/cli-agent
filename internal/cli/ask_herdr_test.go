//go:build !windows

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeHerdr installs a herdr stand-in that logs its argv and returns the log.
func (a *askEnv) fakeHerdr(t *testing.T, extra string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "herdr.log")
	bin := filepath.Join(dir, "herdr")
	script := "#!/bin/sh\n" + extra + "echo \"$@\" >> '" + log + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a.setEnv(map[string]string{"HERDR_PANE_ID": "w1:p3", "HERDR_BIN_PATH": bin})
	return log
}

// herdrStates returns the --state values logged, in order.
func herdrStates(t *testing.T, log string) string {
	t.Helper()
	b, _ := os.ReadFile(log)
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		f := strings.Fields(l)
		for i, w := range f {
			if w == "--state" && i+1 < len(f) {
				out = append(out, f[i+1])
			}
		}
	}
	return strings.Join(out, ",")
}

func TestAskReportsHerdrWorkingThenIdle(t *testing.T) {
	a := newAskEnv(t)
	log := a.fakeHerdr(t, "")
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if got := herdrStates(t, log); got != "working,idle" {
		t.Fatalf("states = %q", got)
	}
	if strings.Contains(a.out.String()+a.err.String(), "report-agent") {
		t.Fatalf("herdr output leaked: %q %q", a.out.String(), a.err.String())
	}
}

// A nested ask (from inside a turn) fails at once and must not touch the
// pane's state: the outer turn is still working.
func TestNestedAskReportsNothingToHerdr(t *testing.T) {
	a := newAskEnv(t)
	log := a.fakeHerdr(t, "")
	a.setEnv(map[string]string{"CLI_AGENT_IN_TURN": "1"})
	if rc := a.run("ask", "--", "hi"); rc != exitUsage {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if b, err := os.ReadFile(log); err == nil {
		t.Fatalf("herdr was called: %q", b)
	}
}

func TestAskReportsHerdrIdleOnError(t *testing.T) {
	a := newAskEnv(t)
	log := a.fakeHerdr(t, "")
	t.Setenv("FAKE_EXITS", "1")
	t.Setenv("FAKE_FIXTURES", "-")
	if rc := a.run("ask", "--", "hi"); rc == 0 {
		t.Fatal("want failure")
	}
	if got := herdrStates(t, log); got != "working,idle" {
		t.Fatalf("states = %q", got)
	}
}

func TestAskReportsHerdrIdleOnInterrupt(t *testing.T) {
	a := newAskEnv(t)
	log := a.fakeHerdr(t, "")
	ready, _ := a.fakeFiles(t)
	t.Setenv("FAKE_FIXTURES", "-")
	t.Setenv("FAKE_SLEEP", "30s")
	a.sendWhenReady(t, ready, syscall.SIGINT)
	if rc := a.run("ask", "--", "hi"); rc != 130 {
		t.Fatalf("rc=%d", rc)
	}
	if got := herdrStates(t, log); got != "working,idle" {
		t.Fatalf("states = %q", got)
	}
}

func TestAskWithoutHerdrPaneReportsNothing(t *testing.T) {
	a := newAskEnv(t)
	log := a.fakeHerdr(t, "")
	a.setEnv(map[string]string{"HERDR_PANE_ID": ""})
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if got := herdrStates(t, log); got != "" {
		t.Fatalf("states = %q", got)
	}
}

func TestAskNotDelayedByHangingHerdr(t *testing.T) {
	a := newAskEnv(t)
	a.fakeHerdr(t, "/bin/sleep 30\n") // PATH holds only the fake claude
	start := time.Now()
	if rc := a.run("ask", "--", "hi"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("ask took %v with a hanging herdr", d)
	}
}
