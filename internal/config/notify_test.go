package config

import (
	"strings"
	"testing"
)

func TestRenderNotifyKey(t *testing.T) {
	c, err := Load(write(t, ""))
	if err != nil || c.Render.Notify != NotifyAuto {
		t.Fatalf("default = %q, %v; want auto", c.Render.Notify, err)
	}
	for _, v := range []string{"auto", "on", "off"} {
		c, err := Load(write(t, "[render]\nnotify=\""+v+"\"\n"))
		if err != nil || c.Render.Notify != v {
			t.Fatalf("%s: got %q, %v", v, c.Render.Notify, err)
		}
	}
	if _, err := Load(write(t, "[render]\nnotify=\"loud\"\n")); err == nil || !strings.Contains(err.Error(), "render.notify") {
		t.Fatalf("bad value accepted or unnamed: %v", err)
	}
	p := write(t, "")
	if err := Set(p, "render.notify", "loud"); err == nil || !IsValueError(err) {
		t.Fatalf("Set(loud) = %v, want a value error", err)
	}
	if err := Set(p, "render.notify", "off"); err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := Get(p, "render.notify"); !ok || v != "off" {
		t.Fatalf("Get = %q %v", v, ok)
	}
}
