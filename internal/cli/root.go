// Package cli holds the subcommand dispatcher and the commands themselves.
// Commands never call os.Exit; they return an exit code that main maps.
package cli

import (
	"fmt"
	"io"
	"os"
	"sort"
	"time"
)

// Env is everything a command may touch outside its arguments, injected so
// commands are testable.
type Env struct {
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(string) string
	// RunInteractive runs an interactive program (an editor) attached to the
	// terminal. Not for non-interactive subprocesses.
	// Nil means the default implementation.
	RunInteractive func(name string, args ...string) error
	// Stdin is the terminal input handed to interactive programs. Nil means os.Stdin.
	Stdin io.Reader
	// Getwd returns the working directory. Nil means os.Getwd.
	Getwd func() (string, error)
	// LookPath finds an executable on PATH. Nil means exec.LookPath.
	LookPath func(string) (string, error)
	// LockTimeout limits how long ask waits for the conversation lock
	// (tests). Zero means no limit: a turn running in another shell is
	// waited for (spec §12.2).
	LockTimeout time.Duration
	// Signals delivers interrupt requests (Ctrl+C) to ask. Nil means
	// SIGINT/SIGTERM from the operating system.
	Signals <-chan os.Signal
	// SessionDir overrides the session store directory. Empty means the
	// default one. `doctor --full` points it at a throw-away folder.
	SessionDir string
	// Scope overrides session.scope when set. `doctor --full` uses a
	// throw-away folder conversation, never the user's main session.
	Scope string
	// ForceTTY makes ask treat Stdout as a terminal (colour and the live
	// status line, still subject to NO_COLOR). For tests.
	ForceTTY bool
	// Version is the binary's version (main.version); Root.Run sets it
	// when empty. It is part of the build identity compared with the
	// daemon's (an older build is replaced by draining it).
	Version string

	// turn is the background turn's folder, set by runAskGuarded for runAsk.
	turn *turnRun
}

// Command is one subcommand. Run receives the arguments after the name.
type Command struct {
	Name    string
	Summary string
	Run     func(env Env, args []string) int
	// Hidden commands are left out of the usage listing.
	Hidden bool
}

// Root is the subcommand dispatcher.
type Root struct {
	version string
	cmds    map[string]Command
}

// NewRoot builds a dispatcher with the built-in commands registered.
func NewRoot(version string) *Root {
	r := &Root{version: version, cmds: map[string]Command{}}
	r.Register(Command{Name: "version", Summary: "print the version", Run: r.runVersion})
	r.Register(Command{Name: "config", Summary: "read and write the config (get K | set K V | path | edit)", Run: runConfig})
	r.Register(Command{Name: "session", Summary: "print the conversation's scope, key and id (main session, or this folder's)", Run: runSession})
	r.Register(Command{Name: "reset", Summary: "forget the conversation (main session: for every shell)", Run: runReset})
	r.Register(Command{Name: "resume", Summary: "list this scope's recent conversations, or switch to one (resume [--backend B] [N])", Run: runResume})
	r.Register(Command{Name: "ask", Summary: "send a message to the AI backend (ask [--backend B] [--mode M] -- MSG)", Run: runAsk})
	r.Register(Command{Name: "warm", Summary: "pre-start a warm backend process for the conversation (warm [--backend B] [--mode M])", Run: runWarm})
	r.Register(Command{Name: "daemon", Summary: "the warm-session daemon (daemon [status|stop])", Run: runDaemon})
	r.Register(Command{Name: "doctor", Summary: "check the setup: binary, config, shell plugin, daemon, socket; --login adds logins, --full one real turn (doctor [--login] [--full] [--json])", Run: r.runDoctor})
	r.Register(Command{Name: "backends", Summary: "list backends and whether they are installed", Run: runBackends})
	r.Register(Command{Name: "hook", Summary: "internal: the main session's Claude Code hook (hook bash-env)", Run: runHook})
	r.Register(Command{Name: "modes", Summary: "list a backend's modes (modes B)", Run: runModes})
	registerAttach(r)
	return r
}

// Register adds (or replaces) a subcommand.
func (r *Root) Register(c Command) { r.cmds[c.Name] = c }

// Run dispatches args (without the program name) and returns the exit code.
func (r *Root) Run(args []string, env Env) int {
	if len(args) == 0 {
		r.usage(env.Stderr)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		r.usage(env.Stdout)
		return 0
	}
	if env.Version == "" {
		env.Version = r.version
	}
	c, ok := r.cmds[args[0]]
	if !ok {
		fmt.Fprintf(env.Stderr, "cli-agent: unknown command %q\n", args[0])
		r.usage(env.Stderr)
		return 2
	}
	return c.Run(env, args[1:])
}

func (r *Root) usage(w io.Writer) {
	fmt.Fprintln(w, "Usage: cli-agent <command> [args]")
	fmt.Fprintln(w, "\nCommands:")
	names := make([]string, 0, len(r.cmds))
	for n, c := range r.cmds {
		if c.Hidden {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(w, "  %-10s %s\n", n, r.cmds[n].Summary)
	}
}

func (r *Root) runVersion(env Env, args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(env.Stderr, "Usage: cli-agent version")
		return 2
	}
	fmt.Fprintf(env.Stdout, "cli-agent %s\n", r.version)
	return 0
}
