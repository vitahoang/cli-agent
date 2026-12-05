package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/vitahoang/cli-agent/internal/render"
	"github.com/vitahoang/cli-agent/internal/session"
	"github.com/vitahoang/cli-agent/internal/termctx"
)

// firstMaxRunes is the longest first message kept in the index.
const firstMaxRunes = 60

// indexFirst turns a user message into the index's one-line label:
// secrets redacted, control characters removed, whitespace collapsed, cut to
// firstMaxRunes (the last one "…" when cut).
func indexFirst(msg string) string {
	s := strings.Join(strings.Fields(render.Sanitize(termctx.Redact(msg))), " ")
	if r := []rune(s); len(r) > firstMaxRunes {
		s = string(r[:firstMaxRunes-1]) + "…"
	}
	return s
}

// indexNow is the clock of index entries (tests).
var indexNow = time.Now

// age is a short relative time: 5m, 3h, 2d.
func age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}

const resumeUsage = "Usage: cli-agent resume [--backend B] [N]"

// runResume lists the current scope's recent conversations, or with N
// switches the conversation to entry N (like reset: under the conversation
// lock, the warm process dropped).
func runResume(env Env, args []string) int {
	c, backendName, pos, rc := sessionTargetArgs(env, "resume", args, 1)
	if c.st == nil {
		return rc
	}
	n := 0
	if len(pos) == 1 {
		if inTurn(env, "resume") {
			return exitUsage
		}
		var err error
		if n, err = strconv.Atoi(pos[0]); err != nil || n < 1 {
			fmt.Fprintf(env.Stderr, "cli-agent: %q is not a conversation number\n%s\n", pos[0], resumeUsage)
			return exitUsage
		}
	}
	st, key := c.st, c.key
	var unlock func()
	if n > 0 {
		var err error
		// waits for a turn running in another shell: it would otherwise store
		// its id again when it ends
		unlock, err = takeLock(context.Background(), st, key, resetLockTimeout, func() {
			fmt.Fprintln(env.Stderr, waitingLine)
		})
		if err != nil {
			fmt.Fprintln(env.Stderr, "cli-agent:", err)
			return 1
		}
		defer unlock()
	}
	all, err := st.IndexList(backendName)
	if err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return 1
	}
	var es []session.Entry // this scope's only: a session resumes from its own folder
	for _, e := range all {
		if e.Key == key {
			es = append(es, e)
		}
	}
	if len(es) == 0 {
		fmt.Fprintf(env.Stderr, "cli-agent: no conversations to resume for %s\n", c.describe(env))
		return exitUsage
	}
	if n == 0 {
		cur, _, _ := st.Get(key)
		now := indexNow()
		for i, e := range es {
			mark := ""
			if cur != "" && e.ID == cur {
				mark = "  ← current"
			}
			fmt.Fprintf(env.Stdout, "%d  %s  %s%s\n", i+1, age(now.Sub(e.Started)), e.First, mark)
		}
		return 0
	}
	if n > len(es) {
		fmt.Fprintf(env.Stderr, "cli-agent: no conversation %d (1-%d)\n", n, len(es))
		return exitUsage
	}
	e := es[n-1]
	if err := st.Put(key, e.ID); err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return 1
	}
	_ = st.Delete(pendingKey(key)) // a pre-warmed id belongs to the old conversation
	dropWarm(env, key)
	fmt.Fprintf(env.Stdout, "✦ resumed: %s\n", e.First)
	return 0
}

// describe names the conversation's scope for messages.
func (c conversation) describe(env Env) string {
	if c.main() {
		return "the main session"
	}
	return tildeHome(c.folder, homeDir(env))
}
