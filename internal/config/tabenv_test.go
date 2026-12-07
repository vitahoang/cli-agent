package config

import "testing"

func TestTabEnvKey(t *testing.T) {
	c, err := Load(write(t, ""))
	if err != nil || !c.Session.TabEnv {
		t.Fatalf("default: %+v %v", c.Session, err)
	}
	c, err = Load(write(t, "[session]\ntab_env = false\n"))
	if err != nil || c.Session.TabEnv {
		t.Fatalf("false: %+v %v", c.Session, err)
	}
	p := write(t, "")
	if v, ok, _ := Get(p, "session.tab_env"); !ok || v != "true" {
		t.Fatalf("get = %q %v", v, ok)
	}
	if err := Set(p, "session.tab_env", "maybe"); err == nil || !IsValueError(err) {
		t.Fatalf("bad bool: %v", err)
	}
	if err := Set(p, "session.tab_env", "false"); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := Get(p, "session.tab_env"); v != "false" {
		t.Fatalf("after set = %q", v)
	}
}
