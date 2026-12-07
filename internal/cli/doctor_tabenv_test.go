//go:build !windows

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func plantSettings(t *testing.T, home, rel, body string) {
	t.Helper()
	p := filepath.Join(home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorWarnsAboutBashAllowRules(t *testing.T) {
	env, out, _ := doctorEnv(t, "1")
	home := env.Getenv("HOME")
	plantSettings(t, home, ".claude/settings.json", `{"permissions":{"allow":["Read","Bash(git status:*)"]}}`)
	plantSettings(t, home, ".claude/settings.local.json", `{"permissions":{"allow":["Bash(ls)"]}}`)
	plantSettings(t, home, ".claude/other.json", `{"permissions":{"allow":["Bash(rm)"]}}`) // not a settings file

	if code := NewRoot("dev").Run([]string{"doctor"}, env); code != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	s := out.String()
	for _, w := range []string{"WARN  tab environment", "~/.claude/settings.json", "~/.claude/settings.local.json", "session.tab_env"} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q in:\n%s", w, s)
		}
	}
	if strings.Contains(s, "git status") || strings.Contains(s, "other.json") {
		t.Errorf("rules or other files shown:\n%s", s)
	}
}

func TestDoctorTabEnvQuietWhenNoRulesOrOff(t *testing.T) {
	env, out, _ := doctorEnv(t, "1")
	home := env.Getenv("HOME")
	// no Bash( rule, a malformed file, a missing one
	plantSettings(t, home, ".claude/settings.json", `{"permissions":{"allow":["Read","Bash"]}}`)
	plantSettings(t, home, ".claude/settings.local.json", `{not json`)
	NewRoot("dev").Run([]string{"doctor"}, env)
	if !strings.Contains(out.String(), "PASS  tab environment") {
		t.Fatalf("%s", out)
	}

	// rules, but the feature is off
	plantSettings(t, home, ".claude/settings.json", `{"permissions":{"allow":["Bash(ls)"]}}`)
	if err := os.WriteFile(env.Getenv("CLI_AGENT_CONFIG"), []byte("[session]\ntab_env = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	NewRoot("dev").Run([]string{"doctor"}, env)
	if !strings.Contains(out.String(), "PASS  tab environment") || !strings.Contains(out.String(), "off") {
		t.Fatalf("%s", out)
	}
}
