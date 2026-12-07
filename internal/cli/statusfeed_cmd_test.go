//go:build linux || darwin || freebsd || netbsd || openbsd

package cli

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/turnfile"
)

type feedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *feedBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *feedBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func feedDir(t *testing.T, st turnfile.Status) *turnfile.Dir {
	t.Helper()
	d, err := turnfile.Open(filepath.Join(t.TempDir(), "turn"))
	if err != nil {
		t.Fatal(err)
	}
	if st.PID == 0 {
		st.PID = os.Getpid()
	}
	if _, err := d.Update(func(s *turnfile.Status) { *s = st }); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestStatusFeedLineFormat(t *testing.T) {
	now := time.Unix(1000, 0)
	d := feedDir(t, turnfile.Status{State: turnfile.Running, Started: 958, Step: "Bash: go test"})
	line, ended, ok := feedLine(d.Path(), now)
	if !ok || ended {
		t.Fatalf("ok=%v ended=%v", ok, ended)
	}
	if want := "running\t42\tBash: go test\t0"; line != want {
		t.Errorf("line = %q, want %q", line, want)
	}
	d2 := feedDir(t, turnfile.Status{State: turnfile.Waiting, Started: 1000, Step: "waiting for another tab"})
	if line, _, _ := feedLine(d2.Path(), now); line != "waiting\t0\twaiting for another tab\t0" {
		t.Errorf("waiting line = %q", line)
	}
	d3 := feedDir(t, turnfile.Status{State: turnfile.Ended, Started: 990, Exit: 3, Step: "x\ty\nz"})
	line, ended, _ = feedLine(d3.Path(), now)
	if !ended || line != "ended\t10\tx y z\t3" {
		t.Errorf("ended line = %q ended=%v", line, ended)
	}
}

func TestStatusFeedDeadTurnCountsAsEnded(t *testing.T) {
	// a killed turn cannot write "ended": its dead pid does
	d := feedDir(t, turnfile.Status{PID: 2147483646, State: turnfile.Running, Started: 1000})
	line, ended, ok := feedLine(d.Path(), time.Unix(1000, 0))
	if !ok || !ended || !strings.HasPrefix(line, "ended\t") || !strings.HasSuffix(line, "\t1") {
		t.Errorf("line = %q ended=%v ok=%v", line, ended, ok)
	}
}

func TestStatusFeedExitsAfterEndedLine(t *testing.T) {
	d := feedDir(t, turnfile.Status{State: turnfile.Ended, Started: 1000, Exit: 2})
	var out feedBuf
	done := make(chan struct{})
	go func() { statusFeed(&out, d.Path(), 10*time.Millisecond, nil, feedOpts{}); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("feed did not exit after the ended line")
	}
	if got := strings.Count(out.String(), "\n"); got != 1 || !strings.HasPrefix(out.String(), "ended\t") {
		t.Errorf("output = %q, want exactly the ended line", out.String())
	}
}

func TestStatusFeedExitsWhenFolderGone(t *testing.T) {
	d := feedDir(t, turnfile.Status{State: turnfile.Running, Started: 1000})
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() { statusFeed(pw, d.Path(), 10*time.Millisecond, nil, feedOpts{}); pw.Close(); close(done) }()
	r := bufio.NewReader(pr)
	if _, err := r.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(d.Path())
	go io.Copy(io.Discard, r)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("feed did not exit when the folder went")
	}
}

func TestStatusFeedExitsWhenReaderGone(t *testing.T) {
	d := feedDir(t, turnfile.Status{State: turnfile.Running, Started: 1000})
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() { statusFeed(pw, d.Path(), 10*time.Millisecond, nil, feedOpts{}); close(done) }()
	pr.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("feed did not exit when its reader went")
	}
}

// --parent PID: a feed whose shell is gone (it may have been inherited by an
// exec'd program or a background job) must not live on.
func TestStatusFeedExitsWhenParentGone(t *testing.T) {
	d := feedDir(t, turnfile.Status{State: turnfile.Running, Started: 1000})
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	var out feedBuf
	done := make(chan struct{})
	go func() {
		statusFeed(&out, d.Path(), 10*time.Millisecond, nil, feedOpts{parent: cmd.Process.Pid})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("feed did not exit when its parent was gone")
	}
}

func TestStatusFeedKeepsRunningWithLiveParent(t *testing.T) {
	d := feedDir(t, turnfile.Status{State: turnfile.Running, Started: 1000})
	var out feedBuf
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		statusFeed(&out, d.Path(), 10*time.Millisecond, stop, feedOpts{parent: os.Getpid()})
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("feed exited with a live parent")
	case <-time.After(150 * time.Millisecond):
	}
	close(stop)
	<-done
}

// A reader that stops reading (a stuck or stopped shell) must not hold the
// feed: a write that blocks for more than the timeout ends it.
func TestStatusFeedExitsWhenWriteBlocks(t *testing.T) {
	d := feedDir(t, turnfile.Status{State: turnfile.Running, Started: 1000})
	pr, pw := io.Pipe() // nobody reads pr
	defer pr.Close()
	done := make(chan struct{})
	go func() {
		statusFeed(pw, d.Path(), 10*time.Millisecond, nil, feedOpts{writeTimeout: 100 * time.Millisecond})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("feed did not exit with a blocked write")
	}
}

func TestStatusFeedParentFlag(t *testing.T) {
	var out, errs bytes.Buffer
	env := Env{Stdout: &out, Stderr: &errs, Getenv: func(string) string { return "" }}
	if rc := NewRoot("v").Run([]string{"status-feed", "--turn-dir", t.TempDir(), "--parent", "x"}, env); rc != exitUsage {
		t.Errorf("rc = %d for a bad --parent, want usage", rc)
	}
}

func TestStatusFeedCadence(t *testing.T) {
	if feedInterval != 200*time.Millisecond {
		t.Errorf("feedInterval = %v, want 200ms", feedInterval)
	}
	d := feedDir(t, turnfile.Status{State: turnfile.Running, Started: 1000})
	var out feedBuf
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { statusFeed(&out, d.Path(), 20*time.Millisecond, stop, feedOpts{}); close(done) }()
	time.Sleep(330 * time.Millisecond)
	close(stop)
	<-done
	// one line at once, then one per tick: about 17; far from a busy loop
	if n := strings.Count(out.String(), "\n"); n < 8 || n > 25 {
		t.Errorf("%d lines in 330 ms at 20 ms, want about 17", n)
	}
}

func TestStatusFeedCommandIsHiddenAndNeedsDir(t *testing.T) {
	var out, errs bytes.Buffer
	env := Env{Stdout: &out, Stderr: &errs, Getenv: func(string) string { return "" }}
	if rc := NewRoot("v").Run([]string{"status-feed"}, env); rc != exitUsage {
		t.Errorf("rc = %d without --turn-dir", rc)
	}
	out.Reset()
	NewRoot("v").Run([]string{"help"}, env)
	if strings.Contains(out.String(), "status-feed") {
		t.Errorf("usage lists the hidden command")
	}
	d := feedDir(t, turnfile.Status{State: turnfile.Ended, Started: 1000})
	out.Reset()
	if rc := NewRoot("v").Run([]string{"status-feed", "--turn-dir", d.Path()}, env); rc != 0 || !strings.HasPrefix(out.String(), "ended\t") {
		t.Errorf("rc = %d out = %q", rc, out.String())
	}
}
