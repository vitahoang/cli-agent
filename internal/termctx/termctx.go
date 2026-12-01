// Package termctx captures recent terminal output (or the last command) to
// send to the AI as context, redacting obvious secrets first.
package termctx

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Source is one way of obtaining terminal context. The bool result reports
// whether the source is available in the current environment.
type Source interface {
	Name() string
	Capture(ctx context.Context, maxLines int) (string, bool, error)
}

// Runner runs a command and returns its stdout.
type Runner func(ctx context.Context, name string, args ...string) (string, error)

// ExecRunner is the real Runner backed by os/exec.
func ExecRunner(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second // a grandchild holding the pipe must not hang us
	out, err := cmd.Output()
	return string(out), err
}

// TmuxSource reads the current pane's scrollback via tmux capture-pane.
// Message is the text being sent: the line the user is typing contains it and
// is dropped from the capture.
type TmuxSource struct {
	Getenv  func(string) string
	Run     Runner
	Message string
}

func (TmuxSource) Name() string { return "tmux" }

func (s TmuxSource) Capture(ctx context.Context, maxLines int) (string, bool, error) {
	if s.Getenv == nil || s.Getenv("TMUX") == "" {
		return "", false, nil
	}
	run := s.Run
	if run == nil {
		run = ExecRunner
	}
	args := []string{"capture-pane", "-p", "-J"}
	if pane := s.Getenv("TMUX_PANE"); pane != "" {
		args = append(args, "-t", pane)
	}
	args = append(args, "-S", "-"+strconv.Itoa(maxLines))
	out, err := run(ctx, "tmux", args...)
	if err != nil {
		return "", false, fmt.Errorf("tmux capture-pane: %w", err)
	}
	return dropTyped(strings.TrimRight(out, " \t\r\n"), s.Message), true, nil
}

// dropTyped removes the trailing lines of pane that hold the message being
// sent (the command line the user just typed). Each line of the message must
// be found, from the last, in the matching trailing line.
func dropTyped(pane, msg string) string {
	var want []string
	for _, l := range strings.Split(msg, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			want = append(want, l)
		}
	}
	lines := strings.Split(pane, "\n")
	n := len(lines)
	for j := len(want) - 1; j >= 0; j-- {
		if n == 0 || !strings.Contains(lines[n-1], want[j]) {
			break
		}
		n--
	}
	if n == len(lines) {
		return pane
	}
	return strings.TrimRight(strings.Join(lines[:n], "\n"), " \t\r\n")
}

// LastCommandSource uses the last command and exit code recorded by the shell hook.
type LastCommandSource struct {
	Cmd  string
	Exit int
	Has  bool
}

func (LastCommandSource) Name() string { return "last-command" }

func (s LastCommandSource) Capture(context.Context, int) (string, bool, error) {
	if !s.Has {
		return "", false, nil
	}
	return fmt.Sprintf("$ %s  (exit %d)", s.Cmd, s.Exit), true, nil
}

// Options controls Build.
type Options struct {
	Enabled  bool
	MaxLines int
	MaxBytes int
}

// Build returns redacted, capped context from the first available source, or
// "" when disabled or nothing is available. Sources that error are skipped.
func Build(ctx context.Context, sources []Source, opts Options) string {
	if !opts.Enabled {
		return ""
	}
	for _, src := range sources {
		out, ok, err := src.Capture(ctx, opts.MaxLines)
		if err != nil || !ok || strings.TrimSpace(out) == "" {
			continue
		}
		return capText(Redact(out), opts.MaxLines, opts.MaxBytes)
	}
	return ""
}

const ellipsis = "…\n"

// capText keeps the last maxLines lines and last maxBytes bytes of s,
// preferring to cut at a line boundary and never inside a UTF-8 sequence.
func capText(s string, maxLines, maxBytes int) string {
	truncated := false
	if maxLines > 0 {
		lines := strings.Split(s, "\n")
		if len(lines) > maxLines {
			s = strings.Join(lines[len(lines)-maxLines:], "\n")
			truncated = true
		}
	}
	if maxBytes > 0 && len(s) > maxBytes {
		truncated = true
		cut := len(s) - maxBytes
		if i := strings.IndexByte(s[cut-1:], '\n'); i >= 0 {
			// cut-1 is the byte before the window: a newline there means the
			// window already starts on a line boundary.
			s = s[cut+i:]
		} else {
			s = s[cut:]
			for len(s) > 0 && !utf8.RuneStart(s[0]) {
				s = s[1:]
			}
		}
	}
	if truncated {
		return ellipsis + s
	}
	return s
}

// Wrap prepends context to prompt as a fenced block. The fence is made longer
// than any backtick run in the context so it cannot be closed early.
func Wrap(context, prompt string) string {
	if context == "" {
		return prompt
	}
	fence := "```"
	for strings.Contains(context, fence) {
		fence += "`"
	}
	return "Terminal context (recent output, may be truncated):\n" +
		fence + "\n" + context + "\n" + fence + "\n\n" + prompt
}
