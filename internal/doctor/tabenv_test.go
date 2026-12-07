package doctor

import (
	"strings"
	"testing"
)

func TestTabEnvCheck(t *testing.T) {
	in := base()
	in.TabEnv = TabEnv{}
	if c := byName(Run(in), "tab environment"); c.Status != Pass || !strings.Contains(c.Detail, "off") {
		t.Fatalf("off: %+v", c)
	}
	in.TabEnv = TabEnv{On: true}
	if c := byName(Run(in), "tab environment"); c.Status != Pass || !strings.Contains(c.Detail, "on") {
		t.Fatalf("on: %+v", c)
	}
	in.TabEnv = TabEnv{On: true, AllowFiles: []string{"~/.claude/settings.json", "~/.claude/settings.local.json"}}
	c := byName(Run(in), "tab environment")
	if c.Status != Warn || !strings.Contains(c.Detail, "~/.claude/settings.json") ||
		!strings.Contains(c.Detail, "Bash(") || !strings.Contains(c.Hint, "session.tab_env") {
		t.Fatalf("rules: %+v", c)
	}
	// rules do not matter when the feature is off
	in.TabEnv = TabEnv{On: false, AllowFiles: []string{"x"}}
	if c := byName(Run(in), "tab environment"); c.Status != Pass {
		t.Fatalf("off with rules: %+v", c)
	}
}
