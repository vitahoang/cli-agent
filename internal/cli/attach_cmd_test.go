//go:build linux || darwin || freebsd || netbsd || openbsd

package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestAttachIsHiddenFromUsage(t *testing.T) {
	var out, errs bytes.Buffer
	NewRoot("v").Run([]string{"help"}, Env{Stdout: &out, Stderr: &errs})
	if strings.Contains(out.String(), "attach") {
		t.Errorf("usage lists the hidden command:\n%s", out.String())
	}
}

func TestAttachUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"attach"}, {"attach", "--turn-dir", t.TempDir(), "--color", "red"}, {"attach", "--turn-dir", t.TempDir(), "x"}} {
		var out, errs bytes.Buffer
		if rc := NewRoot("v").Run(args, Env{Stdout: &out, Stderr: &errs}); rc != 2 {
			t.Errorf("%v: rc = %d, want 2", args, rc)
		}
	}
}
