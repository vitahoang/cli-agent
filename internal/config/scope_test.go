package config

import (
	"strings"
	"testing"
)

func TestSessionScope(t *testing.T) {
	c, err := Load(write(t, ""))
	if err != nil || c.Session.Scope != ScopeMain {
		t.Fatalf("default: %q %v", c.Session.Scope, err)
	}
	c, err = Load(write(t, "[session]\nscope = \"folder\"\n"))
	if err != nil || c.Session.Scope != ScopeFolder {
		t.Fatalf("folder: %q %v", c.Session.Scope, err)
	}
	if _, err := Load(write(t, "[session]\nscope = \"repo\"\n")); err == nil || !strings.Contains(err.Error(), "session.scope") {
		t.Fatalf("bad scope accepted: %v", err)
	}
	p := write(t, "")
	if v, ok, _ := Get(p, "session.scope"); !ok || v != "main" {
		t.Fatalf("get default %q %v", v, ok)
	}
	if err := Set(p, "session.scope", "repo"); err == nil || !IsValueError(err) || !strings.Contains(err.Error(), `"main" or "folder"`) {
		t.Fatalf("Set repo: %v", err)
	}
	if err := Set(p, "session.scope", "folder"); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(p); err != nil || c.Session.Scope != ScopeFolder {
		t.Fatalf("after set: %q %v", c.Session.Scope, err)
	}
}
