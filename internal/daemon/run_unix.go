//go:build !windows

package daemon

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// Run is the daemon's main: it marks inherited descriptors close-on-exec
// (so backends never get them), takes the daemon lock and listens on the
// socket (ErrRunning if another daemon holds the lock), writes daemon.pid
// next to it, and serves until a stop request, SIGTERM/SIGINT, ctx ending,
// or the idle exit. On the way out every warm process is stopped (stdin
// closed, group killed after the grace period), the socket (if still ours)
// and pid file are removed, and only then the lock is released. SIGHUP is
// ignored (the daemon outlives the terminal that started it).
func Run(ctx context.Context, opts RunOptions) error {
	path := opts.Socket
	if path == "" {
		path = SocketPath(os.Getenv, runtime.GOOS)
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	signal.Ignore(syscall.SIGHUP)

	cloexecInherited() // before the lock and listener exist: only inherited fds
	ln, err := listen(path)
	if err != nil {
		return err
	}
	defer ln.Close() // removes the socket file if ours, then releases the lock
	pidFile := filepath.Join(filepath.Dir(path), "daemon.pid")
	pid := strconv.Itoa(os.Getpid())
	if err := os.WriteFile(pidFile, []byte(pid+"\n"), 0o600); err != nil {
		return err
	}
	defer func() {
		// only our own pid file (a successor may have written its own)
		if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) == pid {
			_ = os.Remove(pidFile)
		}
	}()
	// a warm request also refreshes the key-conflict cache when it is stale
	ks := newKeyScanner(ctx)
	return ServeHooks(ctx, socketOnly{ln}, NewManager(Options{Idle: opts.Idle, Build: opts.Build}), Hooks{OnWarm: ks.kick})
}
