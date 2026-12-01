//go:build !windows

package cli

import (
	"os/signal"
	"syscall"
)

// ignoreStopSignals keeps ask from being stopped by job control while it
// runs: Ctrl+Z (SIGTSTP) at the agent-mode prompt, or SIGTTIN/SIGTTOU. A
// stopped ask would hold the conversation lock and leave the shell with a
// suspended job. The backend runs in its own process group, so the terminal
// never sends it these signals.
func ignoreStopSignals() {
	signal.Ignore(syscall.SIGTSTP, syscall.SIGTTIN, syscall.SIGTTOU)
}
