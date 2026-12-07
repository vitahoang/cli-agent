//go:build !windows

package cli

import (
	"fmt"
	"os"
	"time"

	"github.com/vitahoang/cli-agent/internal/render"
	"github.com/vitahoang/cli-agent/internal/turnfile"
)

// turnSupported: --turn-dir and its companions work here.
var turnSupported = true

// runAskToFile runs an ask whose output goes to <turn dir>/out and whose
// progress goes to <turn dir>/status.json (ADR 0006). The reply is rendered
// as for a terminal of o.width columns, with colour as asked, but without the
// live status line: stored output never holds spinner frames. The status
// goes waiting (the conversation lock, the daemon's queue) → running (with
// the current step) → ended (with the exit code), whatever way the turn ends.
//
// What would go to stderr (a backend that is not installed, an unknown mode)
// goes into the output instead: nobody watches the detached process's own
// stderr, and the user must read it when the turn is shown.
func runAskToFile(env Env, o askOpts) (rc int) {
	d, err := turnfile.Open(o.turnDir)
	if err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
		return exitBackendErr
	}
	out, err := d.CreateOut()
	if err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
		return exitBackendErr
	}
	defer out.Close()
	ts := newTurnStatus(d, os.Getpid(), time.Now())
	finished := false
	defer func() {
		if !finished { // a panic is on its way
			rc = exitBackendErr
		}
		ts.end(rc)
	}()

	color := render.ColorEnabled(true, env.Getenv)
	switch o.color {
	case "on":
		color = true
	case "off":
		color = false
	}
	o.turn = &turnRun{status: ts, color: color, width: o.width}
	env.Stdout, env.Stderr = out, out
	rc = runAskTurn(env, o)
	finished = true
	return rc
}
