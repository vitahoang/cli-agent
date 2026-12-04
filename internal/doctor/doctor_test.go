package doctor

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func base() Inputs {
	return Inputs{
		Version:       "1.2.3",
		Exe:           "/usr/bin/cli-agent",
		PluginVersion: "1",
		DaemonVersion: 2,
		Probe:         func() (Daemon, error) { return Daemon{Version: 2, Processes: 1}, nil },
		Socket:        Socket{Path: "/run/u/cli-agent/daemon.sock", Preferred: "/run/u/cli-agent/daemon.sock"},
	}
}

func byName(r Report, name string) Check {
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	return Check{}
}

func TestAllPass(t *testing.T) {
	r := Run(base())
	if r.Failed() {
		t.Fatalf("%+v", r)
	}
	names := []string{}
	for _, c := range r.Checks {
		names = append(names, c.Name)
	}
	want := "binary,config,shell plugin,daemon,socket,key conflicts"
	if strings.Join(names, ",") != want {
		t.Fatalf("order %v", names)
	}
	if c := byName(r, "key conflicts"); c.Status != Skip || !strings.Contains(c.Detail, "coming soon") {
		t.Fatalf("%+v", c)
	}
	if c := byName(r, "binary"); c.Status != Pass || !strings.Contains(c.Detail, "1.2.3") {
		t.Fatalf("%+v", c)
	}
}

func TestConfigFailure(t *testing.T) {
	in := base()
	in.ConfigPath, in.ConfigErr = "/c/config.toml", errors.New("line 3: bad value")
	c := byName(Run(in), "config")
	if c.Status != Fail || !strings.Contains(c.Detail, "bad value") || c.Hint == "" {
		t.Fatalf("%+v", c)
	}
}

func TestPluginChecks(t *testing.T) {
	cases := []struct {
		val  string
		want Status
	}{{"1", Pass}, {"", Warn}, {"0", Fail}, {"x", Fail}, {"99", Fail}}
	for _, k := range cases {
		in := base()
		in.PluginVersion = k.val
		c := byName(Run(in), "shell plugin")
		if c.Status != k.want {
			t.Errorf("%q: %+v", k.val, c)
		}
		if k.want != Pass && c.Hint == "" {
			t.Errorf("%q: no hint", k.val)
		}
	}
}

func TestDaemonChecks(t *testing.T) {
	in := base()
	in.Probe = func() (Daemon, error) { return Daemon{}, ErrNotRunning }
	if c := byName(Run(in), "daemon"); c.Status != Warn || c.Hint == "" {
		t.Fatalf("not running must WARN with a hint: %+v", c)
	}
	in.Probe = func() (Daemon, error) { return Daemon{Version: 1}, nil }
	if c := byName(Run(in), "daemon"); c.Status != Fail || !strings.Contains(c.Detail, "1") || c.Hint == "" {
		t.Fatalf("version mismatch: %+v", c)
	}
	in.Probe = func() (Daemon, error) { return Daemon{}, errors.New("boom") }
	if c := byName(Run(in), "daemon"); c.Status != Fail {
		t.Fatalf("other error: %+v", c)
	}
}

func TestSocketCheck(t *testing.T) {
	in := base()
	c := byName(Run(in), "socket")
	if c.Status != Pass || !strings.Contains(c.Detail, "preferred") {
		t.Fatalf("%+v", c)
	}
	in.Socket = Socket{Path: "/tmp/cli-agent-1/daemon.sock", Preferred: "/very/long/daemon.sock", FellBack: true}
	c = byName(Run(in), "socket")
	if c.Status != Pass || !strings.Contains(c.Detail, "fallback") || !strings.Contains(c.Detail, "/very/long/daemon.sock") {
		t.Fatalf("%+v", c)
	}
}

func TestVerdictNamesFirstFailureAndExit(t *testing.T) {
	in := base()
	in.PluginVersion = "99"
	in.ConfigErr = errors.New("bad")
	r := Run(in)
	if !r.Failed() {
		t.Fatal("must fail")
	}
	if !strings.Contains(r.Verdict, "config") || strings.Contains(r.Verdict, "shell plugin") {
		t.Fatalf("verdict %q", r.Verdict)
	}
	if !strings.Contains(r.Verdict, byName(r, "config").Hint) {
		t.Fatalf("verdict lacks the hint: %q", r.Verdict)
	}
}

func TestWarnDoesNotFail(t *testing.T) {
	in := base()
	in.Probe = func() (Daemon, error) { return Daemon{}, ErrNotRunning }
	r := Run(in)
	if r.Failed() {
		t.Fatal("WARN must not fail")
	}
	if !strings.Contains(r.Verdict, "warning") {
		t.Fatalf("verdict %q", r.Verdict)
	}
}

func TestTextOutput(t *testing.T) {
	in := base()
	in.PluginVersion = "99"
	var b strings.Builder
	Run(in).WriteText(&b)
	out := b.String()
	for _, w := range []string{"PASS  binary", "FAIL  shell plugin", "skip  key conflicts", "  -> "} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
}

func TestJSONOutput(t *testing.T) {
	in := base()
	in.PluginVersion = "99"
	var b strings.Builder
	if err := Run(in).WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var got struct {
		OK      bool   `json:"ok"`
		Verdict string `json:"verdict"`
		Checks  []struct {
			Name, Status, Detail, Hint string
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(b.String()), &got); err != nil {
		t.Fatal(err, b.String())
	}
	if got.OK || len(got.Checks) != 6 || got.Checks[2].Status != "FAIL" || got.Checks[5].Status != "skip" {
		t.Fatalf("%+v", got)
	}
}
