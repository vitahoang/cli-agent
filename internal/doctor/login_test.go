package doctor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
)

func loginIn(probes ...LoginProbe) Inputs {
	in := base()
	in.Login = true
	in.Backends = probes
	return in
}

func TestLoginChecks(t *testing.T) {
	out := func(st backend.LoginState, d string, err error) func(context.Context) (backend.LoginStatus, error) {
		return func(context.Context) (backend.LoginStatus, error) {
			return backend.LoginStatus{State: st, Detail: d}, err
		}
	}
	r := Run(loginIn(
		LoginProbe{Name: "a", Installed: true, Check: out(backend.LoggedIn, "logged in (claude.ai)", nil)},
		LoginProbe{Name: "b", Installed: true, LoginHint: "b login", Check: out(backend.LoggedOut, "logged out", nil)},
		LoginProbe{Name: "c", Installed: true, Check: out(backend.LoginUnknown, "exit status 3", nil)},
		LoginProbe{Name: "d", Installed: true, Check: out(0, "", errors.New("cannot run"))},
		LoginProbe{Name: "e", Installed: true},
		LoginProbe{Name: "f", Installed: false, InstallHint: "install f"},
	))
	want := map[string]Status{"login: a": Pass, "login: b": Fail, "login: c": Warn, "login: d": Warn, "login: e": Skip, "login: f": Skip}
	for n, s := range want {
		if c := byName(r, n); c.Status != s {
			t.Errorf("%s: %+v want %s", n, c, s)
		}
	}
	if c := byName(r, "login: b"); c.Hint != "b login" {
		t.Errorf("hint %+v", c)
	}
	if c := byName(r, "login: e"); !strings.Contains(c.Detail, "no login check for this backend") {
		t.Errorf("%+v", c)
	}
	if c := byName(r, "login: f"); !strings.Contains(c.Detail, "not installed") {
		t.Errorf("%+v", c)
	}
	if !r.Failed() || !strings.HasPrefix(r.Verdict, "FAIL: login: b") {
		t.Errorf("verdict %q", r.Verdict)
	}
}

func TestLoginChecksOnlyWhenAsked(t *testing.T) {
	in := base()
	in.Backends = []LoginProbe{{Name: "a", Installed: true, Check: func(context.Context) (backend.LoginStatus, error) {
		t.Fatal("login check ran without --login")
		return backend.LoginStatus{}, nil
	}}}
	for _, c := range Run(in).Checks {
		if strings.HasPrefix(c.Name, "login") || c.Name == "real turn" {
			t.Fatalf("unexpected %+v", c)
		}
	}
}

func TestFullTurn(t *testing.T) {
	full := func(reply string, err error) Inputs {
		in := loginIn()
		in.Full = func() FullResult {
			return FullResult{Backend: "claude", Elapsed: 1234 * time.Millisecond, Reply: reply, Err: err}
		}
		return in
	}
	c := byName(Run(full("Pong!", nil)), "real turn")
	if c.Status != Pass || !strings.Contains(c.Detail, "1.2s") || !strings.Contains(c.Detail, "claude") {
		t.Fatalf("%+v", c)
	}
	c = byName(Run(full("hello", nil)), "real turn")
	if c.Status != Fail || c.Hint == "" {
		t.Fatalf("%+v", c)
	}
	c = byName(Run(full("", errors.New("exit 3"))), "real turn")
	if c.Status != Fail || !strings.Contains(c.Detail, "exit 3") {
		t.Fatalf("%+v", c)
	}
}
