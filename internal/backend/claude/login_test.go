package claude

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
)

// fakeAuthClaude writes a `claude` script that runs body and returns an
// environment whose PATH finds only it.
func fakeAuthClaude(t *testing.T, body string) []string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return []string{"PATH=" + dir + ":/usr/bin:/bin"}
}

func TestCheckLogin(t *testing.T) {
	const secrets = `"email":"me@example.com","orgName":"Acme","orgId":"abc-123","token":"sk-secret"`
	cases := []struct {
		name, body string
		want       backend.LoginState
		detail     string // substring
	}{
		{"logged in", `echo '{"loggedIn":true,"authMethod":"claude.ai",` + secrets + `}'`, backend.LoggedIn, "claude.ai"},
		{"logged out", `echo '{"loggedIn":false,"authMethod":"none"}'; exit 1`, backend.LoggedOut, "logged out"},
		{"garbage", `echo 'what'; exit 0`, backend.LoginUnknown, "unexpected"},
		{"crash", `echo 'boom: me@example.com' >&2; exit 3`, backend.LoginUnknown, "status 3"},
		{"odd auth method", `echo '{"loggedIn":true,"authMethod":"me@example.com"}'`, backend.LoggedIn, "logged in"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st, err := New().CheckLogin(context.Background(), fakeAuthClaude(t, c.body))
			if err != nil {
				t.Fatal(err)
			}
			if st.State != c.want || !strings.Contains(st.Detail, c.detail) {
				t.Fatalf("%+v", st)
			}
			for _, leak := range []string{"example.com", "Acme", "abc-123", "sk-secret"} {
				if strings.Contains(st.Detail, leak) {
					t.Fatalf("detail leaks %q: %q", leak, st.Detail)
				}
			}
		})
	}
}

func TestCheckLoginMissingBinary(t *testing.T) {
	_, err := New().CheckLogin(context.Background(), []string{"PATH=" + t.TempDir()})
	if err == nil {
		t.Fatal("want an error")
	}
}

func TestCheckLoginTimesOut(t *testing.T) {
	old := loginTimeout
	loginTimeout = 200 * time.Millisecond
	defer func() { loginTimeout = old }()
	env := fakeAuthClaude(t, `exec sleep 5`)
	start := time.Now()
	st, err := New().CheckLogin(context.Background(), env)
	if err != nil || st.State != backend.LoginUnknown || !strings.Contains(st.Detail, "timed out") {
		t.Fatalf("%+v %v", st, err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("did not time out")
	}
}
