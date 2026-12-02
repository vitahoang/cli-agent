package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/vitahoang/cli-agent/internal/config"
)

const configUsage = "Usage: cli-agent config get K | set K V | path | edit\n" +
	"  set rewrites the file; comments are not preserved"

// runConfig exit codes: 0 ok, 1 runtime failure (I/O, malformed file),
// 2 usage error, bad key, bad value or missing key.
func runConfig(env Env, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(env.Stderr, configUsage)
		return 2
	}
	rest := args[1:]
	want := map[string]int{"path": 0, "get": 1, "set": 2, "edit": 0}
	n, known := want[args[0]]
	if !known {
		fmt.Fprintf(env.Stderr, "cli-agent: unknown config subcommand %q\n%s\n", args[0], configUsage)
		return 2
	}
	if len(rest) != n {
		return configUsageErr(env)
	}
	path, err := config.Path(env.Getenv)
	if err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return 1
	}
	switch args[0] {
	case "path":
		fmt.Fprintln(env.Stdout, path)
		return 0
	case "get":
		v, ok, err := config.Get(path, rest[0])
		if err != nil {
			fmt.Fprintln(env.Stderr, "cli-agent:", err)
			if config.IsValueError(err) {
				return 2
			}
			return 1
		}
		if !ok {
			fmt.Fprintf(env.Stderr, "cli-agent: no such key %q\n", rest[0])
			return 2
		}
		fmt.Fprintln(env.Stdout, v)
		return 0
	case "set":
		if err := config.Set(path, rest[0], rest[1]); err != nil {
			fmt.Fprintln(env.Stderr, "cli-agent:", err)
			if config.IsValueError(err) {
				return 2
			}
			return 1
		}
		return 0
	}
	return configEdit(env, path)
}

func configUsageErr(env Env) int {
	fmt.Fprintln(env.Stderr, configUsage)
	return 2
}

// editorCommand builds the program and argv that open path in editor, which
// may carry arguments ("code -w"). On unix the shell does the splitting (as
// git does); on Windows the editor string is split on whitespace.
func editorCommand(goos, editor, path string) (string, []string) {
	if goos == "windows" {
		f := strings.Fields(editor)
		return f[0], append(f[1:], path)
	}
	return "sh", []string{"-c", editor + ` "$1"`, "sh", path}
}

func configEdit(env Env, path string) int {
	editor := env.Getenv("VISUAL")
	if editor == "" {
		editor = env.Getenv("EDITOR")
	}
	if strings.TrimSpace(editor) == "" {
		editor = "vi"
		if runtime.GOOS == "windows" {
			editor = "notepad"
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fmt.Fprintln(env.Stderr, "cli-agent:", err)
		return 1
	}
	run := env.RunInteractive
	if run == nil {
		run = func(name string, args ...string) error {
			c := exec.Command(name, args...)
			c.Stdin, c.Stdout, c.Stderr = env.Stdin, env.Stdout, env.Stderr
			if c.Stdin == nil {
				c.Stdin = os.Stdin
			}
			return c.Run()
		}
	}
	name, args := editorCommand(runtime.GOOS, editor, path)
	if err := run(name, args...); err != nil {
		fmt.Fprintf(env.Stderr, "cli-agent: editor %q failed: %v\n", editor, err)
		return 1
	}
	return 0
}
