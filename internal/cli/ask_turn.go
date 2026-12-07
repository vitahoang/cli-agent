//go:build unix

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// turnSupported: --turn-dir and its companions work here.
var turnSupported = true

// pruneTurns removes the turn folders of dead shells next to dir (keeping dir
// itself), as envtab.Prune does for tab files. A SIGKILLed shell cannot clear
// its own. Only a folder directly inside a directory named "turns" counts: a
// --turn-dir pointed anywhere else never deletes its neighbours.
func pruneTurns(dir string) {
	root := filepath.Dir(dir)
	if filepath.Base(root) != "turns" {
		return
	}
	turnfile.PruneStale(root, filepath.Clean(dir), procExists)
}

// runAskGuarded runs an ask whose output goes to <dir>/out and whose progress
// goes to <dir>/status.json (ADR 0006). It owns the folder: it writes a fresh
// status (this pid, a new turn id, running, not detached) first, then
// replaces out, and whatever way the ask ends (a wrong command line, a
// nested ask, a failure before the turn starts, a panic) it ends the status
// with the exit code.
//
// The turn itself is runAskMain with the folder's status handed over in
// env.turn: the reply is rendered as for a colour terminal (colour as asked,
// no live status line, so stored output holds no spinner frames), and the
// status goes waiting (the conversation lock, the daemon's queue) → running
// (with the current step) → ended.
//
// What would go to stderr (a usage error, a backend that is not installed)
// goes into out instead: nobody reads a detached process's own stderr, and
// the user must see it when the turn is shown. If the folder cannot be
// opened there is nowhere to say so but stderr.
func runAskGuarded(env Env, args []string, dir string) (rc int) {
	d, err := turnfile.Open(dir)
	if err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
		return exitBackendErr
	}
	pruneTurns(dir)
	now := time.Now()
	id := now.UnixNano()
	ts := newTurnStatus(d, os.Getpid(), id, now)
	// the tab going away (the parent, SIGHUP, SIGTERM) interrupts the turn
	watch := startTabWatch(peekParent(args), env.Signals)
	env.Signals = watch.out
	tr := &turnRun{status: ts}
	finished := false
	defer func() {
		if !finished { // a panic is on its way
			rc = exitBackendErr
		}
		// the status ends (and out goes, if the tab is gone) before the
		// signals are released: a late SIGTERM must not find it running
		var detached, lost bool
		rc, detached, lost = ts.end(rc, watch.gone.Load)
		if detached && !lost {
			notifyTurn(env.Getenv, tr.notify, peekParent(args), rc, peekFlag(args, "tty"))
		}
		watch.close()
	}()
	out, err := d.CreateOut(id)
	if err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
		finished = true
		return exitBackendErr
	}
	defer out.Close()
	env.Stdout, env.Stderr = out, out
	env.turn = tr
	rc = runAskMain(env, args)
	finished = true
	return rc
}
