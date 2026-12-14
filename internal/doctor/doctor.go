// Package doctor checks that the pieces of a cli-agent setup fit together:
// the binary, the config, the shell plugin, the daemon and its socket. Every
// check is a pure function of Inputs, so tests inject fakes; the command
// gathers the real values. The offline tier never starts anything.
package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"

	"github.com/vitahoang/cli-agent/internal/keymap"
)

// PluginProtocol is the protocol number the shell plugin must export as
// CLI_AGENT_PLUGIN_VERSION. Bump it (here and in shell/cli-agent.zsh) when
// the plugin and binary stop understanding each other.
const PluginProtocol = 1

// Status is the outcome of one check.
type Status string

const (
	Pass Status = "PASS"
	Fail Status = "FAIL"
	Warn Status = "WARN"
	Skip Status = "skip"
)

// Check is one line of the report.
type Check struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"` // what to try; set on FAIL and WARN
}

// ErrNotRunning is what Inputs.Probe returns when no daemon answers.
var ErrNotRunning = errors.New("no daemon answers")

// Daemon is what a running daemon reported.
type Daemon struct {
	Version   int // protocol version
	Processes int
	Build     string // its build, for display ("" when it reports none)
	// Stale: same protocol, but an older build that this binary's next
	// question replaces (by draining it in place).
	Stale    bool
	Draining bool // it is draining for an upgrade
}

// Socket says which socket path is in use and why.
type Socket struct {
	Path, Preferred string
	FellBack        bool
}

// Inputs is everything the checks look at.
type Inputs struct {
	Version       string // the binary's version
	Exe           string // path of the running binary
	ConfigPath    string
	ConfigErr     error  // nil when the config parses
	PluginVersion string // $CLI_AGENT_PLUGIN_VERSION, "" when unset
	// The plugin also exports which shell loaded it and that shell's pid.
	// Both are inherited by child shells, so they only count when the pid is
	// ParentPID (the shell that ran doctor).
	PluginShell    string // $CLI_AGENT_SHELL
	PluginShellPID string // $CLI_AGENT_SHELL_PID, "" for an older plugin
	LoginShell     string // $SHELL, the fallback for naming the shell
	ParentPID      int    // doctor's parent process
	DaemonVersion  int    // the protocol version this binary speaks
	// Probe asks a running daemon about itself. It must never start one;
	// ErrNotRunning means none answers.
	Probe  func() (Daemon, error)
	Socket Socket
	// Keys returns the key-conflict scan (the cache, or a fresh scan when run
	// by hand). Nil means the check is skipped.
	Keys func() (keymap.Result, error)
	// TabEnv is the per-tab environment state (main session, hook on).
	TabEnv TabEnv

	// Login adds one check per entry of Backends (doctor --login).
	Login    bool
	Backends []LoginProbe
	// Full, when set, runs one real turn (doctor --full) and reports it.
	Full func() FullResult
}

// LoginProbe is one backend's part of the login tier.
type LoginProbe struct {
	Name        string
	Installed   bool // its binary was found on PATH
	InstallHint string
	LoginHint   string
	// Check is the backend's LoginChecker; nil when it has none.
	Check func(context.Context) (backend.LoginStatus, error)
}

// FullResult is what the real turn produced. Reply is the visible answer.
type FullResult struct {
	Backend string
	Elapsed time.Duration
	Reply   string
	Err     error // the turn could not be run or ended in failure
}

// Report is the ordered checks and the verdict.
type Report struct {
	Checks  []Check
	Verdict string
}

// Failed reports whether any check is FAIL (the exit status is then 1).
func (r Report) Failed() bool {
	for _, c := range r.Checks {
		if c.Status == Fail {
			return true
		}
	}
	return false
}

// Run executes the offline checks in order.
func Run(in Inputs) Report {
	r := Report{Checks: []Check{
		checkBinary(in),
		checkConfig(in),
		checkPlugin(in),
		checkDaemon(in),
		checkSocket(in),
		checkKeys(in),
		checkTabEnv(in),
	}}
	if in.Login {
		for _, p := range in.Backends {
			r.Checks = append(r.Checks, checkLogin(p))
		}
	}
	if in.Full != nil {
		r.Checks = append(r.Checks, checkFull(in.Full()))
	}
	r.Verdict = verdict(r.Checks)
	return r
}

func checkBinary(in Inputs) Check {
	d := "cli-agent " + in.Version
	if in.Exe != "" {
		d += " at " + in.Exe
	}
	return Check{Name: "binary", Status: Pass, Detail: d}
}

func checkConfig(in Inputs) Check {
	if in.ConfigErr != nil {
		return Check{Name: "config", Status: Fail, Detail: in.ConfigErr.Error(),
			Hint: "fix the file with `cli-agent config edit` (or delete it to use the defaults)"}
	}
	d := "defaults (no file)"
	if in.ConfigPath != "" {
		d = "parses: " + in.ConfigPath
	}
	return Check{Name: "config", Status: Pass, Detail: d}
}

// ResolveShell names the shell doctor was run from: zsh, bash, fish, pwsh or
// unknown. The plugin's own export is trusted only when it was set by the
// parent shell (an inherited one may name a different shell); otherwise the
// basename of $SHELL decides, minus a login dash and a "-preview" suffix.
// inherited reports that the plugin's exports came from another shell, so
// CLI_AGENT_KEYS is written in that shell's notation and must not be read.
func ResolveShell(in Inputs) (shell string, inherited bool) {
	name := in.LoginShell
	if pid, err := strconv.Atoi(in.PluginShellPID); err == nil && pid == in.ParentPID && in.PluginShell != "" {
		name = in.PluginShell
	} else if in.PluginShellPID != "" {
		// the pid is set but not the parent's: inherited from another shell
		inherited = true
	}
	name = strings.TrimSuffix(strings.TrimPrefix(path.Base(name), "-"), "-preview")
	switch name {
	case "zsh", "bash", "fish", "pwsh":
		return name, inherited
	}
	return "unknown", inherited
}

// pluginSetup is how to load the plugin, and restart is how to get a fresh
// shell, for the named shell.
func pluginSetup(shell string) (setup, restart string) {
	const (
		zsh  = "add `source <path>/cli-agent.plugin.zsh` to ~/.zshrc"
		bash = "add `source <path>/cli-agent.plugin.bash` to ~/.bashrc"
		fish = "run `fisher install <repo>` (or copy conf.d/ and functions/ from the repo into ~/.config/fish)"
		pwsh = "add `Import-Module <path>/shell/CliAgent.psd1` to $PROFILE"
	)
	switch shell {
	case "zsh":
		return zsh, "`exec zsh`"
	case "bash":
		return bash, "`exec bash`"
	case "fish":
		return fish, "`exec fish`"
	case "pwsh":
		return pwsh, "restart pwsh"
	}
	return "load the plugin for your shell: in zsh " + zsh + ", in bash " + bash + ", in fish " + fish + ", in pwsh " + pwsh, "restart the shell"
}

func checkPlugin(in Inputs) Check {
	shell, _ := ResolveShell(in)
	setup, restart := pluginSetup(shell)
	hint := setup + ", then " + restart
	if in.PluginVersion == "" {
		return Check{Name: "shell plugin", Status: Warn, Detail: "not loaded in this shell (CLI_AGENT_PLUGIN_VERSION is unset)", Hint: hint + " (fine when running doctor from another shell or a script)"}
	}
	if pid, err := strconv.Atoi(in.PluginShellPID); in.PluginShellPID != "" && (err != nil || pid != in.ParentPID) {
		return Check{Name: "shell plugin", Status: Warn, Detail: "not loaded in this shell (inherited from another shell)", Hint: hint}
	}
	n, err := strconv.Atoi(in.PluginVersion)
	if err != nil {
		return Check{Name: "shell plugin", Status: Fail, Detail: "CLI_AGENT_PLUGIN_VERSION=" + strconv.Quote(in.PluginVersion) + " is not a number", Hint: hint}
	}
	if n != PluginProtocol {
		return Check{Name: "shell plugin", Status: Fail,
			Detail: fmt.Sprintf("plugin protocol %d, this binary expects %d", n, PluginProtocol),
			Hint:   "update the plugin and the binary together, then restart the shell (" + restart + ")"}
	}
	return Check{Name: "shell plugin", Status: Pass, Detail: fmt.Sprintf("loaded, protocol %d", n)}
}

func checkDaemon(in Inputs) Check {
	d, err := in.Probe()
	switch {
	case errors.Is(err, ErrNotRunning):
		return Check{Name: "daemon", Status: Warn, Detail: "not running",
			Hint: "it starts with the first question or agent-mode toggle; nothing to do unless replies stay slow"}
	case err != nil:
		return Check{Name: "daemon", Status: Fail, Detail: err.Error(),
			Hint: "run `cli-agent daemon stop`, then try again"}
	case d.Version > in.DaemonVersion:
		// never replaced by this binary: its questions run cold
		return Check{Name: "daemon", Status: Fail,
			Detail: fmt.Sprintf("speaks protocol %d, newer than this binary's %d; questions run without warm sessions", d.Version, in.DaemonVersion),
			Hint:   "update this binary, or run `cli-agent daemon stop` to go back to this version's daemon"}
	case d.Version < in.DaemonVersion:
		return Check{Name: "daemon", Status: Warn,
			Detail: fmt.Sprintf("older build (protocol %d), it will be replaced on the next question", d.Version),
			Hint:   "nothing to do: running replies finish first"}
	case d.Draining:
		return Check{Name: "daemon", Status: Warn, Detail: "upgrading: it finishes its running replies, then a new one takes over",
			Hint: "nothing to do"}
	case d.Stale:
		return Check{Name: "daemon", Status: Warn,
			Detail: fmt.Sprintf("older build (%s), it will be replaced on the next question", d.Build),
			Hint:   "nothing to do: running replies finish first"}
	}
	build := ""
	if d.Build != "" {
		build = ", build " + d.Build
	}
	return Check{Name: "daemon", Status: Pass, Detail: fmt.Sprintf("running, protocol %d%s, %d warm session(s)", d.Version, build, d.Processes)}
}

func checkSocket(in Inputs) Check {
	s := in.Socket
	if s.FellBack {
		return Check{Name: "socket", Status: Pass,
			Detail: fmt.Sprintf("fallback %s (preferred %s is %d bytes, over the OS limit)", s.Path, s.Preferred, len(s.Preferred))}
	}
	return Check{Name: "socket", Status: Pass, Detail: "preferred " + s.Path}
}

func checkLogin(p LoginProbe) Check {
	name := "login: " + p.Name
	if !p.Installed {
		return Check{Name: name, Status: Skip, Detail: "not installed (" + p.InstallHint + ")"}
	}
	if p.Check == nil {
		return Check{Name: name, Status: Skip, Detail: "no login check for this backend"}
	}
	// the backend bounds its own time; this is only a backstop
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := p.Check(ctx)
	hint := "run `" + p.LoginHint + "` if questions fail with a login error"
	switch {
	case err != nil:
		return Check{Name: name, Status: Warn, Detail: "could not check: " + err.Error(), Hint: hint}
	case st.State == backend.LoggedIn:
		return Check{Name: name, Status: Pass, Detail: st.Detail}
	case st.State == backend.LoggedOut:
		return Check{Name: name, Status: Fail, Detail: st.Detail, Hint: p.LoginHint}
	}
	return Check{Name: name, Status: Warn, Detail: "unknown: " + st.Detail, Hint: hint}
}

// pong is what the real turn must answer.
const pong = "pong"

func checkFull(f FullResult) Check {
	const name = "real turn"
	secs := fmt.Sprintf("%.1fs", f.Elapsed.Seconds())
	switch {
	case f.Err != nil:
		return Check{Name: name, Status: Fail, Detail: f.Backend + ": " + f.Err.Error() + " (after " + secs + ")",
			Hint: "run `cli-agent ask -- hello` to see the error in full"}
	case !strings.Contains(strings.ToLower(f.Reply), pong):
		return Check{Name: name, Status: Fail, Detail: f.Backend + " answered without \"" + pong + "\" (after " + secs + ")",
			Hint: "run `cli-agent ask -- Reply with exactly the word: pong` and look at the reply"}
	}
	return Check{Name: name, Status: Pass, Detail: f.Backend + " answered in " + secs}
}

const keysHint = "set CLI_AGENT_KEY_TOGGLE (etc.) to another key, or unbind it in Ghostty/macOS"

func checkKeys(in Inputs) Check {
	const name = "key conflicts"
	if in.Keys == nil {
		return Check{Name: name, Status: Skip, Detail: "not checked"}
	}
	r, err := in.Keys()
	if err != nil {
		return Check{Name: name, Status: Warn, Detail: "could not scan: " + err.Error(),
			Hint: "run `cli-agent doctor` again"}
	}
	if len(r.Conflicts) > 0 {
		lines := make([]string, len(r.Conflicts))
		for i, c := range r.Conflicts {
			lines[i] = c.Line()
		}
		return Check{Name: name, Status: Warn, Detail: strings.Join(append(lines, skippedNote(r)...), "\n"), Hint: keysHint}
	}
	d := "nothing to check (no Ghostty found, not macOS)"
	if len(r.Sources) > 0 {
		d = "no conflicts (checked " + strings.Join(r.Sources, ", ") + ")"
	}
	if len(r.Errors) > 0 {
		d += "; could not read: " + strings.Join(r.Errors, "; ")
	}
	if n := skippedNote(r); len(n) > 0 {
		d += "; " + n[0]
	}
	return Check{Name: name, Status: Pass, Detail: d}
}

// skippedNote is the note about keys the scan could not read (none when it
// read them all). It is a note on the check: those keys are simply not checked.
func skippedNote(r keymap.Result) []string {
	if len(r.Skipped) == 0 {
		return nil
	}
	return []string{"skipped a key it cannot read: " + strings.Join(r.Skipped, "; ")}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func verdict(cs []Check) string {
	for _, c := range cs {
		if c.Status == Fail {
			return "FAIL: " + c.Name + ": " + firstLine(c.Detail) + ". Try: " + c.Hint
		}
	}
	for _, c := range cs {
		if c.Status == Warn {
			return "OK with a warning: " + c.Name + ": " + firstLine(c.Detail) + ". " + c.Hint
		}
	}
	return "OK"
}

// WriteText prints one line per check (a hint on the line below when the
// check did not pass), then the verdict.
func (r Report) WriteText(w io.Writer) {
	for _, c := range r.Checks {
		// a multi-line detail (one conflict per line) lines up under the first
		fmt.Fprintf(w, "%-4s  %-14s %s\n", c.Status, c.Name, strings.ReplaceAll(c.Detail, "\n", "\n"+strings.Repeat(" ", 21)))
		if c.Hint != "" {
			fmt.Fprintf(w, "      -> %s\n", c.Hint)
		}
	}
	fmt.Fprintf(w, "\n%s\n", r.Verdict)
}

// WriteJSON prints {"ok","verdict","checks"}.
func (r Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(struct {
		OK      bool    `json:"ok"`
		Verdict string  `json:"verdict"`
		Checks  []Check `json:"checks"`
	}{!r.Failed(), r.Verdict, r.Checks})
}
