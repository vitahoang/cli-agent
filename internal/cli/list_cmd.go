package cli

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/cli-agent/cli-agent/internal/backend"
	_ "github.com/cli-agent/cli-agent/internal/backend/claude" // registers itself
	"github.com/cli-agent/cli-agent/internal/config"
)

func loadConfigFor(env Env) (config.Config, error) {
	path, err := config.Path(env.Getenv)
	if err != nil {
		return config.Config{}, err
	}
	return config.Load(path)
}

// installed reports whether b's binary is on PATH. A path through
// /copilot-shim/ is VS Code's shim, not a real install.
func installed(env Env, b backend.Backend) bool {
	look := env.LookPath
	if look == nil {
		look = exec.LookPath
	}
	p, err := look(b.Binary())
	if err != nil {
		return false
	}
	return !strings.Contains(strings.ReplaceAll(p, "\\", "/"), "/copilot-shim/")
}

func runBackends(env Env, args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(env.Stderr, "Usage: cli-agent backends")
		return 2
	}
	cfg, err := loadConfigFor(env)
	if err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return 1
	}
	all := backend.All() // sorted by name
	ordered := make([]backend.Backend, 0, len(all))
	for _, b := range all {
		if b.Name() == cfg.DefaultBackend {
			ordered = append(ordered, b)
		}
	}
	for _, b := range all {
		if b.Name() != cfg.DefaultBackend {
			ordered = append(ordered, b)
		}
	}
	for _, b := range ordered {
		state := "missing"
		if installed(env, b) {
			state = "installed"
		}
		fmt.Fprintf(env.Stdout, "%s\t%s\n", b.Name(), state)
	}
	return 0
}

func runModes(env Env, args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(env.Stderr, "Usage: cli-agent modes BACKEND")
		return 2
	}
	b, ok := backend.Get(args[0])
	if !ok {
		fmt.Fprintf(env.Stderr, "cli-agent: unknown backend %q\n", args[0])
		return 2
	}
	cfg, err := loadConfigFor(env)
	if err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return 1
	}
	var names, dangerous []string
	for _, m := range b.Modes() {
		if !m.Dangerous {
			names = append(names, m.Name)
		} else if cfg.AllowDangerousModes {
			dangerous = append(dangerous, m.Name)
		}
	}
	names = append(names, dangerous...)
	if def := cfg.DefaultMode[b.Name()]; def != "" {
		for i, n := range names {
			if n == def {
				rest := append(append([]string{}, names[:i]...), names[i+1:]...)
				names = append([]string{n}, rest...)
				break
			}
		}
	}
	for _, n := range names {
		fmt.Fprintln(env.Stdout, n)
	}
	return 0
}
