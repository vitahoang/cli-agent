package main

import (
	"os"

	"github.com/cli-agent/cli-agent/internal/cli"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	env := cli.Env{Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv, Stdin: os.Stdin}
	os.Exit(cli.NewRoot(version).Run(os.Args[1:], env))
}
