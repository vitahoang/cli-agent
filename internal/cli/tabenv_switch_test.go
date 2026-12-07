//go:build !windows

package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// session.tab_env = false: the main session gets no hook and nothing is
// recorded.
func TestTabEnvSwitchOff(t *testing.T) {
	w := newWarmEnv(t, "t1")
	if err := os.WriteFile(w.cfg, []byte("[session]\ntab_env = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc := w.run("ask", "--mode", "manual", "--", "one"); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, w.err.String())
	}
	if sp := w.spawns(); len(sp) != 1 || settingsArg(sp[0].Argv) != "" {
		t.Fatalf("spawns %+v", sp)
	}
	if _, err := os.Stat(filepath.Join(w.state, "cli-agent", "env")); err == nil {
		t.Fatal("an environment was recorded with tab_env = false")
	}
}
