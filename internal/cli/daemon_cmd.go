package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/vitahoang/cli-agent/internal/daemon"
)

const winUnsupported = "warm sessions are not supported on Windows yet"

const daemonUsage = "Usage: cli-agent daemon [status|stop|--serve]"

func runDaemon(env Env, args []string) int {
	if !daemonSupported() {
		fmt.Fprintln(env.Stderr, winUnsupported)
		return 2
	}
	sub := "status"
	if len(args) > 1 {
		fmt.Fprintln(env.Stderr, daemonUsage)
		return 2
	}
	if len(args) == 1 {
		sub = args[0]
	}
	switch sub {
	case "--serve":
		return daemonServe(env)
	case "status":
		return daemonStatus(env)
	case "stop":
		return daemonStop(env)
	}
	fmt.Fprintln(env.Stderr, daemonUsage)
	return 2
}

// daemonServe runs the daemon in the foreground (the auto-spawn target).
func daemonServe(env Env) int {
	cfg, err := loadConfigFor(env)
	if err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
		return exitBackendErr
	}
	err = daemon.Run(context.Background(), daemon.RunOptions{
		Socket: socketFor(env),
		Idle:   time.Duration(cfg.Daemon.IdleMinutes) * time.Minute,
	})
	if err != nil && !errors.Is(err, daemon.ErrRunning) {
		fmt.Fprintf(env.Stderr, "cli-agent: daemon: %v\n", err)
		return exitBackendErr
	}
	return 0
}

func daemonStatus(env Env) int {
	sock := socketFor(env)
	procs, err := daemon.Client{Socket: sock}.Status()
	if err != nil {
		if errors.Is(err, daemon.ErrConnection) {
			fmt.Fprintln(env.Stdout, "daemon not running")
			return 0
		}
		fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
		return exitBackendErr
	}
	head := "daemon running"
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(sock), "daemon.pid")); err == nil {
		head += " (pid " + strings.TrimSpace(string(b)) + ")"
	}
	fmt.Fprintf(env.Stdout, "%s, socket %s\n", head, sock)
	if len(procs) == 0 {
		fmt.Fprintln(env.Stdout, "no warm sessions")
		return 0
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "BACKEND\tMODE\tSESSION\tIDLE\tSTATE\tPID\tKEY")
	for _, p := range procs {
		state := "idle"
		if p.Busy {
			state = "busy"
		}
		key := p.Key
		if len(key) > 16 {
			key = key[:16] + "…"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%ds\t%s\t%d\t%s\n", p.Backend, p.Mode, p.SessionID, p.IdleSeconds, state, p.PID, key)
	}
	_ = tw.Flush()
	return 0
}

func daemonStop(env Env) int {
	err := daemon.Client{Socket: socketFor(env)}.Stop()
	switch {
	case err == nil:
		return 0
	case errors.Is(err, daemon.ErrConnection):
		fmt.Fprintln(env.Stdout, "daemon not running")
		return 0
	}
	fmt.Fprintf(env.Stderr, "cli-agent: %v\n", err)
	return exitBackendErr
}
