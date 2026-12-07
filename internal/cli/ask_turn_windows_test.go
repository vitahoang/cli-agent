//go:build windows

package cli

import (
	"strings"
	"testing"
)

// Background turns do not exist on Windows: the hidden flags say so.
func TestTurnFlagsRefusedOnWindows(t *testing.T) {
	var out, errb strings.Builder
	rc := NewRoot("dev").Run([]string{"ask", "--turn-dir", t.TempDir(), "--", "hi"},
		Env{Stdout: &out, Stderr: &errb, Getenv: func(string) string { return "" }})
	if rc != exitUsage || !strings.Contains(errb.String(), "--turn-dir is not supported on this platform") {
		t.Fatalf("rc=%d err=%q", rc, errb.String())
	}
}
