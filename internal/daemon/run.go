package daemon

import "time"

// RunOptions configures Run.
type RunOptions struct {
	// Socket is the socket path; empty means SocketPath(os.Getenv, runtime.GOOS).
	Socket string
	// Idle is the idle timeout per warm process and for the daemon itself
	// (default 10 minutes).
	Idle time.Duration
	// Build is what status reports about this daemon (SelfBuild).
	Build Build
}
