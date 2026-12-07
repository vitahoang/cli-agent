package herdr

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fake writes a shell script that logs its argv, one call per line.
func fake(t *testing.T, extra string) (bin, log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("sh scripts as fakes")
	}
	dir := t.TempDir()
	log = filepath.Join(dir, "log")
	bin = filepath.Join(dir, "herdr")
	script := "#!/bin/sh\n" + extra + "echo \"$@\" >> '" + log + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func lines(t *testing.T, log string) []string {
	t.Helper()
	b, _ := os.ReadFile(log)
	s := strings.TrimSpace(string(b))
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func TestWorkingThenIdle(t *testing.T) {
	bin, log := fake(t, "")
	r := New(envOf(map[string]string{"HERDR_PANE_ID": "w1:p2", "HERDR_BIN_PATH": bin}), nil)
	r.Working()
	r.Idle()
	got := lines(t, log)
	if len(got) != 2 {
		t.Fatalf("calls = %q", got)
	}
	var seqs []int64
	for i, state := range []string{"working", "idle"} {
		want := "pane report-agent w1:p2 --source cli-agent --agent cli-agent --state " + state + " --seq "
		if !strings.HasPrefix(got[i], want) {
			t.Fatalf("call %d = %q, want prefix %q", i, got[i], want)
		}
		n, err := strconv.ParseInt(strings.TrimPrefix(got[i], want), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, n)
	}
	if seqs[1] <= seqs[0] {
		t.Errorf("seq not increasing: %v", seqs)
	}
}

func TestBinFromPath(t *testing.T) {
	bin, log := fake(t, "")
	look := func(name string) (string, error) {
		if name != "herdr" {
			t.Errorf("looked up %q", name)
		}
		return bin, nil
	}
	r := New(envOf(map[string]string{"HERDR_PANE_ID": "p"}), look)
	r.Idle()
	if len(lines(t, log)) != 1 {
		t.Fatal("not called via PATH")
	}
}

func TestNoopWithoutPaneID(t *testing.T) {
	bin, log := fake(t, "")
	r := New(envOf(map[string]string{"HERDR_BIN_PATH": bin}), exec.LookPath)
	r.Working()
	r.Idle()
	if got := lines(t, log); got != nil {
		t.Fatalf("calls = %q", got)
	}
}

func TestNoopWithoutBinary(t *testing.T) {
	look := func(string) (string, error) { return "", exec.ErrNotFound }
	r := New(envOf(map[string]string{"HERDR_PANE_ID": "p"}), look)
	r.Working()
	r.Idle() // must not panic or print
}

func TestHangingHerdrIsBounded(t *testing.T) {
	bin, _ := fake(t, "sleep 30\n")
	r := New(envOf(map[string]string{"HERDR_PANE_ID": "p", "HERDR_BIN_PATH": bin}), nil)
	r.Timeout = 200 * time.Millisecond
	start := time.Now()
	r.Working()
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("Working blocked for %v", d)
	}
	r.Idle()
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestNilReporterIsSafe(t *testing.T) {
	var r *Reporter
	r.Working()
	r.Idle()
}
