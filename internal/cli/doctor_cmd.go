package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/config"
	"github.com/vitahoang/cli-agent/internal/daemon"
	"github.com/vitahoang/cli-agent/internal/doctor"
	"github.com/vitahoang/cli-agent/internal/keymap"
	"github.com/vitahoang/cli-agent/internal/render"
)

const doctorUsage = "Usage: cli-agent doctor [--login] [--full] [--json]"

// fullPrompt is the one real turn of `doctor --full`.
const fullPrompt = "Reply with exactly the word: pong"

// runDoctor is the setup check. The offline tier only reads: it never starts
// the daemon. --login also asks each installed backend whether you are logged
// in; --full (which implies --login) also sends one real turn. Exit status 1
// when any check fails.
func (r *Root) runDoctor(env Env, args []string) int {
	var asJSON, login, full bool
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "--login":
			login = true
		case "--full":
			full, login = true, true
		default:
			fmt.Fprintln(env.Stderr, doctorUsage)
			return 2
		}
	}
	in := r.doctorInputs(env)
	if login {
		in.Login = true
		in.Backends = loginProbes(env)
	}
	if full {
		note := env.Stdout
		if asJSON {
			note = env.Stderr // keep stdout valid JSON
		}
		in.Full = func() doctor.FullResult {
			fmt.Fprintln(note, "note: --full sends one real question (\""+fullPrompt+"\"); it uses a little quota.")
			return runFullTurn(env)
		}
	}
	rep := doctor.Run(in)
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

// loginProbes is one probe per registered backend.
func loginProbes(env Env) []doctor.LoginProbe {
	var out []doctor.LoginProbe
	for _, be := range backend.All() {
		p := doctor.LoginProbe{Name: be.Name(), Installed: installed(env, be), InstallHint: be.InstallHint(), LoginHint: be.LoginHint()}
		if lc, ok := be.(backend.LoginChecker); ok {
			p.Check = func(ctx context.Context) (backend.LoginStatus, error) { return lc.CheckLogin(ctx, nil) }
		}
		out = append(out, p)
	}
	return out
}

// runFullTurn sends fullPrompt to the default backend through the normal ask
// path (the daemon, falling back to a cold run exactly like `ask`), in the
// backend's default mode.
//
// It must not touch the user's conversation. The throw-away is a fresh empty
// temporary folder as the working directory (so the conversation key, the
// daemon's warm process and the backend's own project differ from any real
// one) and a session store inside it (Env.SessionDir), so nothing is stored
// for the user's folders. The folder and the warm process are removed after.
// The terminal context (last command, tmux) is left out of the prompt.
func runFullTurn(env Env) (res doctor.FullResult) {
	cfg, err := loadConfigFor(env)
	if err != nil {
		return doctor.FullResult{Err: err}
	}
	name := cfg.DefaultBackend
	res.Backend = name
	be, ok := backend.Get(name)
	if !ok {
		res.Err = fmt.Errorf("unknown default backend %q", name)
		return res
	}
	if !installed(env, be) {
		res.Err = fmt.Errorf("not installed (%s)", be.InstallHint())
		return res
	}
	tmp, err := os.MkdirTemp("", "cli-agent-doctor-")
	if err != nil {
		res.Err = err
		return res
	}
	defer os.RemoveAll(tmp)
	if p, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = p
	}

	var out, errb bytes.Buffer
	e := env
	e.Stdout, e.Stderr = &out, &errb
	e.Getwd = func() (string, error) { return tmp, nil }
	e.SessionDir = filepath.Join(tmp, "sessions")
	e.Scope = config.ScopeFolder // never the user's main session (nor its warm process)
	e.Stdin = nil
	base := env.Getenv
	e.Getenv = func(k string) string {
		switch k {
		case "CLI_AGENT_LAST_CMD", "CLI_AGENT_LAST_EXIT", "TMUX":
			return ""
		}
		return base(k)
	}

	start := time.Now()
	rc := runAsk(e, []string{"--backend", name, "--mode", be.Modes()[0].Name, "--", fullPrompt})
	res.Elapsed = time.Since(start)
	res.Reply = out.String()

	if useDaemon(e, be) { // best effort: end the throw-away warm process
		if c, _ := sessionFor(e, config.ScopeFolder, name); c.key != "" {
			ctx, cancel := context.WithTimeout(context.Background(), dropWedged*4)
			_, _ = daemon.Client{Socket: socketFor(e)}.Drop(ctx, c.key)
			cancel()
		}
	}
	if rc != 0 {
		detail := strings.Join(strings.Fields(render.Sanitize(errb.String()+" "+out.String())), " ")
		if len(detail) > 200 {
			detail = strings.ToValidUTF8(detail[:200], "") + "..."
		}
		res.Err = fmt.Errorf("ask exited with status %d: %s", rc, detail)
	}
	return res
}

func (r *Root) doctorInputs(env Env) doctor.Inputs {
	in := doctor.Inputs{
		Version:        r.version,
		PluginVersion:  env.Getenv("CLI_AGENT_PLUGIN_VERSION"),
		PluginShell:    env.Getenv("CLI_AGENT_SHELL"),
		PluginShellPID: env.Getenv("CLI_AGENT_SHELL_PID"),
		LoginShell:     env.Getenv("SHELL"),
		ParentPID:      os.Getppid(),
		DaemonVersion:  daemon.Version,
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
		d := doctor.Daemon{Version: p.Version, Processes: p.Processes, Draining: p.Draining}
		if p.Version == daemon.Version {
			d.Build = describeBuild(p.Build)
			d.Stale = p.Stale(daemon.SelfBuild(env.Version))
		}
		return d, err
	}
	shell, inherited := doctor.ResolveShell(in) // the notation CLI_AGENT_KEYS is written in
	in.Keys = func() (keymap.Result, error) { return keyScan(env, shell, inherited) }
	in.TabEnv = tabEnvInput(env)
	return in
}

// keyScan is the key-conflict result for doctor: the daemon's cache for this
// shell when it is fresh for the shell's current keys, otherwise a scan right
// now (doctor is run by hand, so it may), which it also stores for the shell
// warning. When the plugin's exports are inherited from another shell, keys is
// empty: CLI_AGENT_KEYS is in that shell's notation, so the resolved shell's
// defaults are used instead.
func keyScan(env Env, shell string, inherited bool) (keymap.Result, error) {
	dir := keymap.StateDir(env.Getenv, runtime.GOOS, homeDir(env))
	keys := env.Getenv("CLI_AGENT_KEYS")
	if inherited {
		keys = ""
	}
	e := keymap.RealEnv()
	if env.LookPath != nil {
		e.LookPath = env.LookPath
	}
	if r, err := keymap.ReadCache(dir, shell); err == nil && keymap.Fresh(r, shell, keys, e.Now()) {
		return r, nil
	}
	r := keymap.Scan(context.Background(), shell, keys, e)
	_ = keymap.WriteCache(dir, shell, r) // best effort: the report does not depend on it
	return r, nil
}
