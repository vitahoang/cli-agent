//go:build linux || darwin || freebsd || netbsd || openbsd

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTurnDirPrintsTabFolder(t *testing.T) {
	rt := shortRuntimeDir(t)
	env := func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return rt
		}
		return ""
	}
	var out, errs bytes.Buffer
	rc := NewRoot("v").Run([]string{"turn-dir", "--tab", "123:/dev/pts/4"}, Env{Stdout: &out, Stderr: &errs, Getenv: env})
	if rc != 0 {
		t.Fatalf("rc = %d, stderr %q", rc, errs.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 {
		t.Errorf("output = %q, want the folder alone", out.String())
	}
	got := lines[0]
	base := filepath.Join(rt, "cli-agent", "turns") + string(filepath.Separator)
	if !strings.HasPrefix(got, base) || !strings.Contains(got, "123") {
		t.Errorf("path = %q, want a folder under %q for tab 123", got, base)
	}
}

func TestTurnDirRefusesBadTabAndIsHidden(t *testing.T) {
	var out, errs bytes.Buffer
	if rc := NewRoot("v").Run([]string{"turn-dir", "--tab", "../x"}, Env{Stdout: &out, Stderr: &errs, Getenv: func(string) string { return "" }}); rc == 0 {
		t.Errorf("bad tab accepted: %q", out.String())
	}
	out.Reset()
	NewRoot("v").Run([]string{"help"}, Env{Stdout: &out, Stderr: &errs})
	if strings.Contains(out.String(), "turn-dir") {
		t.Errorf("usage lists the hidden command")
	}
}

// shortRuntimeDir is a runtime dir short enough that the socket stays under
// it (macOS temp dirs are long enough to push everything to the /tmp
// fallback).
func shortRuntimeDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "ca")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}
