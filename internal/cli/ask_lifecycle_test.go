//go:build !windows

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// sendWhenReady sends sig on a.sigs once the fake child has announced it is
// running (FAKE_READY file exists), then waits a moment so it has settled.
func (a *askEnv) sendWhenReady(t *testing.T, ready string, sigs ...os.Signal) {
	t.Helper()
	go func() {
		for i := 0; i < 500; i++ {
			if _, err := os.Stat(ready); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		for _, s := range sigs {
			a.sigs <- s
		}
	}()
}

func (a *askEnv) fakeFiles(t *testing.T) (ready, pid string) {
	t.Helper()
	d := t.TempDir()
	ready, pid = filepath.Join(d, "ready"), filepath.Join(d, "pid")
	t.Setenv("FAKE_READY", ready)
	t.Setenv("FAKE_PID", pid)
	return
}

func gone(t *testing.T, pidFile string) bool {
	t.Helper()
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("pid file: %v", err)
	}
	pid, _ := strconv.Atoi(string(b))
	for i := 0; i < 100; i++ {
		if err := syscall.Kill(pid, 0); err != nil {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func TestAskCtrlCBeforeInitStoresNothing(t *testing.T) {
	a := newAskEnv(t)
	ready, pid := a.fakeFiles(t)
	t.Setenv("FAKE_FIXTURES", "-")
	t.Setenv("FAKE_SLEEP", "30s")
	a.sendWhenReady(t, ready, syscall.SIGINT)
	start := time.Now()
	if rc := a.run("ask", "--", "hi"); rc != 130 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if time.Since(start) > 10*time.Second || !gone(t, pid) {
		t.Fatal("child not killed")
	}
	if got, ok, _ := a.store().Get(a.key()); ok {
		t.Fatalf("stored %q although the stream never reported a session", got)
	}
}

func TestAskCtrlCAfterInitStoresReportedID(t *testing.T) {
	a := newAskEnv(t)
	ready, _ := a.fakeFiles(t)
	b, _ := os.ReadFile(fixDir + "text.jsonl")
	initOnly := filepath.Join(t.TempDir(), "init.jsonl")
	os.WriteFile(initOnly, []byte(strings.SplitN(string(b), "\n", 4)[2]+"\n"), 0o644)
	t.Setenv("FAKE_FIXTURES", initOnly)
	t.Setenv("FAKE_SLEEP", "30s")
	a.sendWhenReady(t, ready, syscall.SIGINT)
	if rc := a.run("ask", "--", "hi"); rc != 130 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if got, ok, _ := a.store().Get(a.key()); !ok || got != reportedID {
		t.Fatalf("stored %q ok=%v want %q", got, ok, reportedID)
	}
}

func TestAskInterruptIgnoredEscalatesToKill(t *testing.T) {
	a := newAskEnv(t)
	ready, pid := a.fakeFiles(t)
	t.Setenv("FAKE_FIXTURES", "-")
	t.Setenv("FAKE_SLEEP", "30s")
	t.Setenv("FAKE_IGNORE_INT", "1")
	a.sendWhenReady(t, ready, syscall.SIGINT)
	start := time.Now()
	if rc := a.run("ask", "--", "hi"); rc != 130 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if d := time.Since(start); d < 2*time.Second || d > 5*time.Second {
		t.Fatalf("took %v, want 2s..5s (grace then SIGKILL)", d)
	}
	if !gone(t, pid) {
		t.Fatal("child still alive")
	}
}

func TestAskDoubleInterruptKillsImmediately(t *testing.T) {
	a := newAskEnv(t)
	ready, pid := a.fakeFiles(t)
	t.Setenv("FAKE_FIXTURES", "-")
	t.Setenv("FAKE_SLEEP", "30s")
	t.Setenv("FAKE_IGNORE_INT", "1")
	a.sendWhenReady(t, ready, syscall.SIGINT, syscall.SIGINT)
	start := time.Now()
	if rc := a.run("ask", "--", "hi"); rc != 130 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("took %v, want immediate", d)
	}
	if !gone(t, pid) {
		t.Fatal("child still alive")
	}
}

func TestAskHangupIsAnInterrupt(t *testing.T) {
	// the shell wiring registers SIGHUP too; a SIGHUP delivered on the
	// signal channel must interrupt the child like Ctrl+C
	a := newAskEnv(t)
	ready, pid := a.fakeFiles(t)
	t.Setenv("FAKE_FIXTURES", "-")
	t.Setenv("FAKE_SLEEP", "30s")
	a.sendWhenReady(t, ready, syscall.SIGHUP)
	start := time.Now()
	if rc := a.run("ask", "--", "hi"); rc != 130 || time.Since(start) > 5*time.Second || !gone(t, pid) {
		t.Fatalf("rc=%d after %v", rc, time.Since(start))
	}
}

func TestAskSignalsRegisteredIncludeSIGHUP(t *testing.T) {
	if !containsSig(askSignals, syscall.SIGHUP) || !containsSig(askSignals, syscall.SIGINT) || !containsSig(askSignals, syscall.SIGTERM) {
		t.Fatalf("askSignals = %v", askSignals)
	}
}

func containsSig(l []os.Signal, s os.Signal) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestAskGrandchildHoldingStdoutDoesNotHang(t *testing.T) {
	a := newAskEnv(t)
	sleeper := filepath.Join(t.TempDir(), "sleeper")
	t.Setenv("FAKE_BG_SLEEPER", sleeper)
	start := time.Now()
	rc := a.run("ask", "--", "hi")
	if rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	// The grandchild sleeps 30 s. ask itself waits up to waitDelay (2 s) for
	// it to let go of the pipes; the rest is process start-up, which under
	// -race and a loaded machine can take seconds. Anything well below the
	// grandchild's 30 s proves ask did not wait for it.
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("took %v: ask waited for the grandchild", d)
	}
	if !strings.Contains(a.out.String(), "hello from claude") {
		t.Fatalf("out=%q", a.out.String())
	}
	if !gone(t, sleeper) {
		t.Fatal("grandchild survived; the process group should be killed")
	}
}

// Ctrl+Z (SIGTSTP) and background tty access (SIGTTIN/SIGTTOU) must not stop
// ask: a stopped ask would hold the conversation lock, and the shell would
// get a suspended job instead of its prompt back.
func TestAskIgnoresJobControlStops(t *testing.T) {
	a := newAskEnv(t)
	ready, _ := a.fakeFiles(t)
	t.Setenv("FAKE_SLEEP", "1s")
	fx, _ := filepath.Abs(fixDir + "text.jsonl")
	t.Setenv("FAKE_FIXTURES", fx)
	t.Setenv("CLI_AGENT_CONFIG", a.cfg)
	t.Setenv("HOME", a.home)
	t.Setenv("XDG_STATE_HOME", a.state)
	out, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	cmd := exec.Command(os.Args[0], "ask", "--", "hi")
	cmd.Env = append(os.Environ(), "CLI_AGENT_TEST_RUN_CLI=1", "CLI_AGENT_NO_DAEMON=1")
	cmd.Dir = a.cwd
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	defer syscall.Kill(pid, syscall.SIGKILL)
	for i := 0; i < 500; i++ {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, s := range []syscall.Signal{syscall.SIGTSTP, syscall.SIGTTIN, syscall.SIGTTOU} {
		if err := syscall.Kill(pid, s); err != nil {
			t.Fatal(err)
		}
	}
	var ws syscall.WaitStatus
	if _, err := syscall.Wait4(pid, &ws, syscall.WUNTRACED, nil); err != nil {
		t.Fatal(err)
	}
	if ws.Stopped() {
		syscall.Kill(pid, syscall.SIGCONT)
		t.Fatalf("ask was stopped by signal %d", int(ws.StopSignal()))
	}
	b, _ := os.ReadFile(out.Name())
	if !ws.Exited() || ws.ExitStatus() != 0 || !strings.Contains(string(b), "hello from claude") {
		t.Fatalf("status %v, output %q", ws, b)
	}
}
