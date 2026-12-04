package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/vitahoang/cli-agent/internal/backend"
)

// loginTimeout bounds `claude auth status` (a variable so tests can shorten it).
var loginTimeout = 10 * time.Second

// authMethodRE keeps only a plain word like "claude.ai" or "api_key" from
// the status output; anything else could identify the user.
var authMethodRE = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,24}$`)

var _ backend.LoginChecker = (*Claude)(nil)

// CheckLogin runs `claude auth status --json`. Claude exits 1 when logged
// out but still prints the JSON, so the output is read first and the exit
// status only decides when there is no usable JSON. Nothing from the output
// except a short auth method name (claude.ai, ...) is kept: the JSON also has
// an email and organisation, which must not reach the report.
func (*Claude) CheckLogin(ctx context.Context, env []string) (backend.LoginStatus, error) {
	if env == nil {
		env = os.Environ()
	}
	bin, err := lookPathIn(env, "claude")
	if err != nil {
		return backend.LoginStatus{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "auth", "status", "--json")
	cmd.Env = env
	cmd.WaitDelay = time.Second
	var stdout bytes.Buffer
	cmd.Stdout = &stdout // stderr is dropped: it may echo identifying text
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return backend.LoginStatus{Detail: fmt.Sprintf("`claude auth status` timed out after %s", loginTimeout)}, nil
	}
	var out struct {
		LoggedIn   *bool  `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if json.Unmarshal(stdout.Bytes(), &out) == nil && out.LoggedIn != nil {
		if !*out.LoggedIn {
			return backend.LoginStatus{State: backend.LoggedOut, Detail: "logged out"}, nil
		}
		d := "logged in"
		if authMethodRE.MatchString(out.AuthMethod) && out.AuthMethod != "none" {
			d += " (" + out.AuthMethod + ")"
		}
		return backend.LoginStatus{State: backend.LoggedIn, Detail: d}, nil
	}
	var ee *exec.ExitError
	if errors.As(runErr, &ee) {
		return backend.LoginStatus{Detail: fmt.Sprintf("`claude auth status` exited with status %d", ee.ExitCode())}, nil
	}
	if runErr != nil {
		return backend.LoginStatus{}, runErr
	}
	return backend.LoginStatus{Detail: "unexpected output from `claude auth status`"}, nil
}

// lookPathIn finds name on the PATH in env, not the process's own.
func lookPathIn(env []string, name string) (string, error) {
	if runtime.GOOS == "windows" { // PATHEXT rules: leave them to the standard library
		return exec.LookPath(name)
	}
	path := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v // the last one wins
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}
