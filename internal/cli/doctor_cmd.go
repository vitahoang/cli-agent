package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"

	"github.com/vitahoang/cli-agent/internal/config"
	"github.com/vitahoang/cli-agent/internal/daemon"
	"github.com/vitahoang/cli-agent/internal/doctor"
	"github.com/vitahoang/cli-agent/internal/keymap"
)

const doctorUsage = "Usage: cli-agent doctor [--json]"

// runDoctor is the offline setup check. It only reads: it never starts the
// daemon. Exit status 1 when any check fails.
func (r *Root) runDoctor(env Env, args []string) int {
	asJSON := false
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "--json":
		asJSON = true
	default:
		fmt.Fprintln(env.Stderr, doctorUsage)
		return 2
	}
	rep := doctor.Run(r.doctorInputs(env))
	if asJSON {
		if err := rep.WriteJSON(env.Stdout); err != nil {
			fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
			return exitBackendErr
		}
	} else {
		rep.WriteText(env.Stdout)
	}
	if rep.Failed() {
		return 1
	}
	return 0
}

func (r *Root) doctorInputs(env Env) doctor.Inputs {
	in := doctor.Inputs{
		Version:       r.version,
		PluginVersion: env.Getenv("CLI_AGENT_PLUGIN_VERSION"),
		DaemonVersion: daemon.Version,
	}
	in.Exe, _ = os.Executable()
	if path, err := config.Path(env.Getenv); err != nil {
		in.ConfigErr = err
	} else {
		in.ConfigPath = path
		if _, err := os.Stat(path); err != nil {
			in.ConfigPath = "" // no file: the defaults apply
		}
		_, in.ConfigErr = config.Load(path)
	}
	si := daemon.ResolveSocket(env.Getenv, runtime.GOOS, os.Getuid())
	in.Socket = doctor.Socket{Path: si.Path, Preferred: si.Preferred, FellBack: si.FellBack}
	in.Probe = func() (doctor.Daemon, error) {
		if !daemonSupported() {
			return doctor.Daemon{}, doctor.ErrNotRunning
		}
		p, err := daemon.Client{Socket: si.Path}.Probe()
		if errors.Is(err, daemon.ErrConnection) {
			return doctor.Daemon{}, doctor.ErrNotRunning
		}
		return doctor.Daemon{Version: p.Version, Processes: p.Processes}, err
	}
	in.Keys = func() (keymap.Result, error) { return keyScan(env) }
	return in
}

// keyScan is the key-conflict result for doctor: the daemon's cache when it
// is fresh for the shell's current keys, otherwise a scan right now (doctor is
// run by hand, so it may), which it also stores for the shell warning.
func keyScan(env Env) (keymap.Result, error) {
	dir := keymap.StateDir(env.Getenv, runtime.GOOS, homeDir(env))
	keys := env.Getenv("CLI_AGENT_KEYS")
	e := keymap.RealEnv()
	if env.LookPath != nil {
		e.LookPath = env.LookPath
	}
	if r, err := keymap.ReadCache(dir); err == nil && keymap.Fresh(r, keys, e.Now()) {
		return r, nil
	}
	r := keymap.Scan(context.Background(), keys, e)
	_ = keymap.WriteCache(dir, r) // best effort: the report does not depend on it
	return r, nil
}
