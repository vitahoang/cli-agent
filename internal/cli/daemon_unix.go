//go:build !windows

package cli

import (
	"os"
	"os/exec"
	"syscall"
)

// spawnKeys are the environment variables that locate the daemon's socket,
// state and config. They are copied from env into the daemon's environment
// (a no-op when env is the process environment), so an injected Env and the
// daemon agree.
var spawnKeys = []string{"HOME", "XDG_RUNTIME_DIR", "XDG_STATE_HOME", "XDG_CONFIG_HOME", "CLI_AGENT_CONFIG"}

// spawnDaemon starts `cli-agent daemon --serve` fully detached: a new
// session (it survives the terminal), stdin/stdout/stderr on /dev/null, and
// the current environment (the daemon's warm processes inherit it).
func spawnDaemon(env Env) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "daemon", "--serve")
	cmd.Dir = "/"
	cmd.Env = os.Environ()
	for _, k := range spawnKeys {
		if v := env.Getenv(k); v != "" {
			cmd.Env = append(cmd.Env, k+"="+v) // the last duplicate wins
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = nil // only 0-2 (/dev/null); the daemon marks any inherited fd close-on-exec
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() // reap it if it exits while we are still running
	return nil
}
