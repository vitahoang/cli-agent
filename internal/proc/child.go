package proc

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	stderrLimit = 8 << 10
	waitDelay   = 2 * time.Second
)

// Child is a long-lived process started by StartChild, in its own process
// group (on Linux it also dies with this process). Its stdin and stdout are
// pipes and the tail of its stderr is kept.
type Child struct {
	// Stdin is the write end of the child's stdin. Closing it wakes a Write
	// blocked on a full pipe (it fails with os.ErrClosed).
	Stdin io.WriteCloser
	// Stdout is the read end of the child's stdout: a plain OS pipe, so
	// Wait never closes it under a reader and nothing copies it between
	// reads. The owner closes it.
	Stdout *os.File

	cmd    *exec.Cmd
	stderr tailBuffer
	done   chan struct{}
	err    error // valid after done
}

// StartChild starts argv in dir with env, finding argv[0] on env's PATH (not
// on this process's).
func StartChild(argv, env []string, dir string) (*Child, error) {
	path, err := lookPath(argv[0], env)
	if err != nil {
		return nil, err
	}
	c := &Child{done: make(chan struct{})}
	cmd := &exec.Cmd{Path: path, Args: argv, Env: env, Dir: dir, Stderr: &c.stderr, WaitDelay: waitDelay}
	if c.Stdin, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		c.Stdin.Close()
		return nil, err
	}
	cmd.Stdout = pw
	if err := Start(cmd); err != nil {
		c.Stdin.Close()
		pr.Close()
		pw.Close()
		return nil, err
	}
	pw.Close()
	c.cmd, c.Stdout = cmd, pr
	go func() {
		c.err = cmd.Wait()
		_ = Kill(cmd.Process) // leftovers of the process group
		close(c.done)
	}()
	return c, nil
}

// PID is the child's process id.
func (c *Child) PID() int { return c.cmd.Process.Pid }

// Done is closed once the child has exited and was waited for.
func (c *Child) Done() <-chan struct{} { return c.done }

// Exited reports whether Done is closed.
func (c *Child) Exited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// Kill kills the child's process group at once. It does not wait.
func (c *Child) Kill() { _ = Kill(c.cmd.Process) }

// Stop closes stdin, kills the group if the child has not exited within
// grace, and returns once it has exited.
func (c *Child) Stop(grace time.Duration) {
	_ = c.Stdin.Close()
	t := time.NewTimer(grace)
	defer t.Stop()
	select {
	case <-c.done:
	case <-t.C:
		c.Kill()
		<-c.done
	}
}

// ExitCode is the child's exit status once Done is closed, -1 before that or
// if it was killed by a signal.
func (c *Child) ExitCode() int {
	if !c.Exited() {
		return -1
	}
	var ee *exec.ExitError
	if errors.As(c.err, &ee) {
		return ee.ExitCode()
	}
	if c.err == nil {
		return 0
	}
	return -1
}

// Stderr is the tail of the child's stderr since the last ResetStderr.
func (c *Child) Stderr() string { return c.stderr.String() }

// ResetStderr forgets the stderr collected so far.
func (c *Child) ResetStderr() { c.stderr.Reset() }

// lookPath finds file on env's PATH (the last PATH entry wins, as in
// os/exec). Relative PATH elements are skipped: they would resolve against
// this process's directory, not the client's.
func lookPath(file string, env []string) (string, error) {
	if strings.ContainsRune(file, os.PathSeparator) {
		return file, nil
	}
	path := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, file)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s: executable file not found in the client's PATH", file)
}

// tailBuffer keeps the last stderrLimit bytes written to it since the last
// Reset.
type tailBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > stderrLimit {
		t.b = append(t.b[:0:0], t.b[len(t.b)-stderrLimit:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) Reset() {
	t.mu.Lock()
	t.b = nil
	t.mu.Unlock()
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(bytes.ToValidUTF8(t.b, nil))
}
