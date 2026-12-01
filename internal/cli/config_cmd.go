package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/cli-agent/cli-agent/internal/config"
)

const configUsage = "Usage: cli-agent config get K | set K V | path | edit"

// runConfig exit codes: 0 ok, 1 runtime failure (I/O, malformed file),
// 2 usage error, bad value or missing key.
func runConfig(env Env, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(env.Stderr, configUsage)
		return 2
	}
	path, err := config.Path(env.Getenv)
	if err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return 1
	}
	rest := args[1:]
	switch args[0] {
	case "path":
		if len(rest) != 0 {
			return configUsageErr(env)
		}
		fmt.Fprintln(env.Stdout, path)
		return 0
	case "get":
		if len(rest) != 1 {
			return configUsageErr(env)
		}
		v, ok, err := config.Get(path, rest[0])
		if err != nil {
			fmt.Fprintln(env.Stderr, "cli-agent:", err)
			return 1
		}
		if !ok {
			fmt.Fprintf(env.Stderr, "cli-agent: no such key %q\n", rest[0])
			return 2
		}
		fmt.Fprintln(env.Stdout, v)
		return 0
	case "set":
		if len(rest) != 2 {
			return configUsageErr(env)
		}
		if err := config.Set(path, rest[0], rest[1]); err != nil {
			fmt.Fprintln(env.Stderr, "cli-agent:", err)
			if config.IsValueError(err) {
				return 2
			}
			return 1
		}
		return 0
	case "edit":
		if len(rest) != 0 {
			return configUsageErr(env)
		}
		return configEdit(env, path)
	}
	fmt.Fprintf(env.Stderr, "cli-agent: unknown config subcommand %q\n%s\n", args[0], configUsage)
	return 2
}

func configUsageErr(env Env) int {
	fmt.Fprintln(env.Stderr, configUsage)
	return 2
}

func configEdit(env Env, path string) int {
	editor := env.Getenv("EDITOR")
	if editor == "" {
		editor = env.Getenv("VISUAL")
	}
	if editor == "" {
		editor = "vi"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return 1
	}
	run := env.Exec
	if run == nil {
		run = func(name string, args ...string) error {
			c := exec.Command(name, args...)
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			return c.Run()
		}
	}
	if err := run(editor, path); err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: editor %q failed: %v\n", editor, err)
		return 1
	}
	return 0
}
