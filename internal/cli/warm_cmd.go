package cli

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/daemon"
)

const warmUsage = "Usage: cli-agent warm [--backend B] [--mode M]"

// runWarm prepares a warm backend process for this folder's conversation. It
// is meant to run in the background from the shell: it prints nothing on
// success and returns as soon as the daemon has accepted the request (it does
// not wait for the backend to initialise).
//
// With a stored session id the process resumes it. Without one, warm presets
// a new id and stores it as the conversation's "pending" id, which the next
// ask uses (as a new session) so it finds this process; ask promotes it to
// the stored id after the first successful turn.
func runWarm(env Env, args []string) int {
	if !daemonSupported() {
		fmt.Fprintln(env.Stderr, winUnsupported)
		return 2
	}
	fs := flag.NewFlagSet("warm", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	backendFlag := fs.String("backend", "", "backend name")
	modeFlag := fs.String("mode", "", "permission mode")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(env.Stderr, warmUsage)
		return exitUsage
	}
	tg, rc := resolveTarget(env, *backendFlag, *modeFlag)
	if tg == nil {
		return rc
	}
	if _, ok := tg.be.(backend.Warmer); !ok {
		fmt.Fprintf(env.Stderr, "cli-agent: %s has no warm sessions\n", tg.name)
		return exitUsage
	}
	cwd, err := tg.runDir(env)
	if err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
		return exitBackendErr
	}
	req := daemon.Request{Op: daemon.OpWarm, Key: tg.key, Backend: tg.name, Mode: tg.mode, Cwd: cwd}
	req.Model, req.NoMCP = modelAndMCP(tg.cfg, tg.name)
	req.Env = clientEnv()
	req.Settings = tabEnvSettings(env, tg) // the same process as ask's

	stored, has, err := tg.st.Get(tg.key)
	if err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
		return exitBackendErr
	}
	wrotePending := false
	if has {
		req.SessionID, req.Resume = stored, true
	} else {
		id, ok, _ := tg.st.Get(pendingKey(tg.key))
		if !ok {
			if id, err = newUUID(); err != nil {
				fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
				return exitBackendErr
			}
			if err := tg.st.Put(pendingKey(tg.key), id); err != nil {
				fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
				return exitBackendErr
			}
			wrotePending = true
		}
		req.SessionID = id
	}
	fail := func(msg string) int {
		if wrotePending {
			_ = tg.st.Delete(pendingKey(tg.key))
		}
		fmt.Fprintf(env.Stderr, "cli-agent: warm: %s\n", msg)
		return exitBackendErr
	}

	cl := daemon.Client{Socket: socketFor(env)}
	ctx := context.Background()
	spawn := func() error { return spawnDaemon(env) }
	if err := daemon.Ensure(ctx, cl.Socket, spawn); err != nil {
		return fail(err.Error())
	}
	// An older daemon is asked to upgrade (and the next ask follows it to
	// its successor); nothing is warmed in it, nor in a draining one.
	dc := &daemonCheck{self: daemon.SelfBuild(env.Version)}
	cold, err := checkDaemon(cl, spawn, dc)
	switch {
	case err != nil:
		return fail(err.Error())
	case cold != "":
		return fail(cold)
	case dc.upgraded && !dc.stopped:
		if wrotePending {
			_ = tg.st.Delete(pendingKey(tg.key))
		}
		return 0
	}
	end, err := cl.Warm(ctx, req)
	if err == nil && end.Reason == daemon.ReasonVersion && end.V < daemon.Version && !dc.stopped {
		if err = restartDaemon(cl, spawn); err == nil {
			end, err = cl.Warm(ctx, req)
		}
	}
	switch {
	case err != nil:
		return fail(err.Error())
	case end.Reason == daemon.ReasonBusy, end.Reason == daemon.ReasonUpgrading:
		// a turn runs (or waits) there; the process is warm by definition.
		// A pending id made up just now was not used: do not leave it.
		if wrotePending {
			_ = tg.st.Delete(pendingKey(tg.key))
		}
		return 0
	case !end.OK:
		return fail(end.Reason)
	}
	return 0
}
