// Package herdr reports an agent's state to herdr, the terminal workspace for
// AI coding agents, when cli-agent runs inside one of its panes.
//
// The interface is herdr's documented agent-report command
// (https://herdr.dev/docs/add-herdr-support/):
//
//	"$HERDR_BIN_PATH" pane report-agent "$HERDR_PANE_ID" \
//	    --source S --agent A --state working|idle|blocked --seq N
//
// Outside a herdr pane (no HERDR_PANE_ID, or no herdr binary) every call does
// nothing. Failures are ignored and nothing is ever printed.
package herdr

import (
	"context"
	"os/exec"
	"strconv"
	"sync"
	"time"
)

const (
	source = "cli-agent"
	// DefaultTimeout bounds each herdr call.
	DefaultTimeout = time.Second
	// workingGrace is how long Idle lets a quick working report finish, so
	// the two arrive in order, before it drops it.
	workingGrace = 50 * time.Millisecond
)

// Reporter sends working/idle reports. A nil Reporter is a no-op.
type Reporter struct {
	// Timeout bounds each call; zero means DefaultTimeout.
	Timeout time.Duration

	bin, pane string

	mu     sync.Mutex
	cancel context.CancelFunc // the in-flight Working report
	done   chan struct{}
}

// New returns a Reporter for the pane named by HERDR_PANE_ID, using the binary
// in HERDR_BIN_PATH or else found with lookPath ("herdr"; nil means
// exec.LookPath). If either is missing it returns nil, a no-op Reporter.
func New(getenv func(string) string, lookPath func(string) (string, error)) *Reporter {
	pane := getenv("HERDR_PANE_ID")
	if pane == "" {
		return nil
	}
	bin := getenv("HERDR_BIN_PATH")
	if bin == "" {
		if lookPath == nil {
			lookPath = exec.LookPath
		}
		p, err := lookPath("herdr")
		if err != nil {
			return nil
		}
		bin = p
	}
	return &Reporter{bin: bin, pane: pane}
}

// Working reports "working" in the background; it returns at once.
func (r *Reporter) Working() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	r.cancel, r.done = cancel, done
	seq := seqNow()
	go func() {
		defer close(done)
		r.run(ctx, "working", seq)
	}()
}

// Idle reports "idle" and waits for it (at most the timeout), so it is sent
// before the process exits. A "working" report still in flight is dropped.
func (r *Reporter) Idle() {
	if r == nil {
		return
	}
	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.cancel, r.done = nil, nil
	r.mu.Unlock()
	if cancel != nil {
		select {
		case <-done:
		case <-time.After(workingGrace):
			cancel()
			<-done
		}
	}
	r.run(context.Background(), "idle", seqNow())
}

// seqNow is the report number: herdr drops reports whose number is not higher
// than the last accepted one, so a nanosecond timestamp works across runs.
func seqNow() int64 { return time.Now().UnixNano() }

func (r *Reporter) run(ctx context.Context, state string, seq int64) {
	t := r.Timeout
	if t == 0 {
		t = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.bin, "pane", "report-agent", r.pane,
		"--source", source, "--agent", source, "--state", state, "--seq", strconv.FormatInt(seq, 10))
	// no stdio: nothing is printed and no pipe can keep us waiting
	_ = cmd.Run()
}
