//go:build linux || darwin || freebsd || netbsd || openbsd

package cli

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestTurnDirPrintsTabFolder(t *testing.T) {
	rt := t.TempDir()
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
	// line 1 the folder; an optional line 2 "parent": ask takes --parent/--tty
	if len(lines) > 2 || (len(lines) == 2 && lines[1] != "parent") {
		t.Errorf("output = %q, want the folder and maybe \"parent\"", out.String())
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

// This binary's ask takes --parent/--tty (with --turn-dir), so the plugin
// must be told to pass them.
func TestTurnDirSaysAskTakesParent(t *testing.T) {
	if !turnSupported {
		t.Skip("no background turns here")
	}
	if !askKnowsParent(Env{Stdout: io.Discard, Stderr: io.Discard, Getenv: func(string) string { return "" }}) {
		t.Fatal("askKnowsParent = false, but ask takes --parent and --tty")
	}
}
