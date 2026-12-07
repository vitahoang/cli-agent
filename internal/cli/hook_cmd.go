package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/vitahoang/cli-agent/internal/envtab"
	"github.com/vitahoang/cli-agent/internal/session"
)

// maxHookInput bounds the hook JSON read from stdin.
const maxHookInput = 16 << 20

// hookEnviron is the hook's own environment (a variable for tests).
var hookEnviron = os.Environ

// runHook is `cli-agent hook bash-env [<current.sh>]`, the Claude Code
// PreToolUse hook the main session's process runs before each Bash command
// (spec §12 item 6a). It reads the hook JSON on stdin and, for a Bash call,
// prints an updatedInput whose command first sources current.sh, the
// environment of the tab whose turn is running.
//
// It also unsets the variables the process inherited that the tab does not
// have (envtab.Unsets), so another tab's AWS_PROFILE cannot leak in; only
// names are ever put in the command.
//
// It never decides anything: no permissionDecision, so the permission mode
// still applies to the command. Anything else (another tool, malformed
// input, no current.sh yet, bad arguments) prints nothing and exits 0: the
// tool runs unchanged; a hook problem never blocks one. It never prints the
// environment.
func runHook(env Env, args []string) int {
	if len(args) < 1 || len(args) > 2 || args[0] != "bash-env" {
		return 0
	}
	var current string
	if len(args) == 2 {
		current = args[1]
	} else {
		current = envtab.Current(envDir(env))
	}
	if !filepath.IsAbs(current) {
		return 0
	}
	// No current.sh (no ask has recorded a tab yet, or even the neutral
	// file could not be written): leave the command alone, exactly as
	// without the hook. The safe choice: unsetting on a guess could break a
	// command, and the unset list needs the file to know the tab's names.
	if fi, err := os.Stat(current); err != nil || !fi.Mode().IsRegular() {
		return 0
	}
	cur, err := os.ReadFile(current)
	if err != nil {
		return 0
	}
	in := env.Stdin
	if in == nil {
		in = os.Stdin
	}
	b, err := io.ReadAll(io.LimitReader(in, maxHookInput+1))
	if err != nil || len(b) > maxHookInput {
		return 0
	}
	out, ok := bashEnvOutput(b, envtab.Prefix(current, envtab.Unsets(hookEnviron(), cur)))
	if !ok {
		return 0
	}
	_, _ = env.Stdout.Write(out)
	return 0
}

// bashEnvOutput is the hook's answer to the hook input b: the Bash tool's
// input with prefix put before its command (every other field kept).
func bashEnvOutput(b []byte, prefix string) ([]byte, bool) {
	var hin struct {
		ToolName  string                     `json:"tool_name"`
		ToolInput map[string]json.RawMessage `json:"tool_input"`
	}
	if json.Unmarshal(b, &hin) != nil || hin.ToolName != "Bash" || hin.ToolInput == nil {
		return nil, false
	}
	var cmd string
	if json.Unmarshal(hin.ToolInput["command"], &cmd) != nil || strings.TrimSpace(cmd) == "" {
		return nil, false
	}
	if !strings.HasPrefix(cmd, prefix) {
		cmd = prefix + cmd
	}
	var raw bytes.Buffer
	renc := json.NewEncoder(&raw)
	renc.SetEscapeHTML(false)
	if renc.Encode(cmd) != nil {
		return nil, false
	}
	hin.ToolInput["command"] = bytes.TrimSuffix(raw.Bytes(), []byte("\n"))
	type specific struct {
		HookEventName string                     `json:"hookEventName"`
		UpdatedInput  map[string]json.RawMessage `json:"updatedInput"`
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(struct {
		H specific `json:"hookSpecificOutput"`
	}{specific{"PreToolUse", hin.ToolInput}}) != nil {
		return nil, false
	}
	return buf.Bytes(), true
}

// envDir is the folder of the recorded tab environments,
// $XDG_STATE_HOME/cli-agent/env (beside the sessions folder).
func envDir(env Env) string {
	return filepath.Join(filepath.Dir(session.DefaultDir(env.Getenv, runtime.GOOS, homeDir(env))), "env")
}
