package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
)

type listFakeBackend struct {
	name  string
	bin   string
	modes []backend.Mode
}

func (f listFakeBackend) Name() string                     { return f.name }
func (f listFakeBackend) Binary() string                   { return f.bin }
func (f listFakeBackend) Modes() []backend.Mode            { return f.modes }
func (listFakeBackend) SessionStyle() backend.SessionStyle { return backend.Preset }
func (listFakeBackend) Command(backend.Request) (backend.Invocation, error) {
	return backend.Invocation{}, nil
}
func (listFakeBackend) Parse(io.Reader, chan<- event.Event) error { return nil }
func (listFakeBackend) LoginHint() string                         { return "" }
func (listFakeBackend) InstallHint() string                       { return "" }
func (listFakeBackend) ModeChangeOnResume() bool                  { return true }
func (listFakeBackend) ValidSessionID(string) bool                { return true }

func registerFake(t *testing.T, b listFakeBackend) {
	t.Helper()
	backend.Register(b)
	t.Cleanup(func() { backend.Unregister(b.name) })
}

func listEnv(t *testing.T, cfg string, look func(string) (string, error)) *cfgEnv {
	t.Helper()
	c := newCfgEnv(t, cfg, nil)
	c.env.LookPath = look
	return c
}

func (c *cfgEnv) runCmd(args ...string) int {
	c.out.Reset()
	c.err.Reset()
	return NewRoot("dev").Run(args, c.env)
}

func found(m map[string]string) func(string) (string, error) {
	return func(n string) (string, error) {
		if p, ok := m[n]; ok {
			return p, nil
		}
		return "", errors.New("not found")
	}
}

func TestBackendsInstalledVsMissing(t *testing.T) {
	c := listEnv(t, "", found(map[string]string{"claude": "/usr/bin/claude"}))
	if rc := c.runCmd("backends"); rc != 0 || c.out.String() != "claude\tinstalled\n" {
		t.Fatalf("rc=%d out=%q", rc, c.out.String())
	}
	c = listEnv(t, "", found(nil))
	if rc := c.runCmd("backends"); rc != 0 || c.out.String() != "claude\tmissing\n" {
		t.Fatalf("rc=%d out=%q", rc, c.out.String())
	}
}

func TestBackendsDefaultFirstAndShim(t *testing.T) {
	registerFake(t, listFakeBackend{name: "zzfake", bin: "zzbin"})
	registerFake(t, listFakeBackend{name: "aafake", bin: "aabin"})
	look := found(map[string]string{
		"claude": "/usr/bin/claude",
		"zzbin":  "/x/copilot-shim/zzbin",
		"aabin":  "/usr/bin/aabin",
	})
	c := listEnv(t, "default_backend = \"zzfake\"\n", look)
	want := "zzfake\tmissing\naafake\tinstalled\nclaude\tinstalled\n"
	if rc := c.runCmd("backends"); rc != 0 || c.out.String() != want {
		t.Fatalf("rc=%d out=%q want=%q", rc, c.out.String(), want)
	}
}

func TestBackendsDefaultLookPathAndPlain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake #!/bin/sh executable on PATH: not supported on Windows")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", dir)
	c := newCfgEnv(t, "", nil) // LookPath nil -> exec.LookPath
	if rc := c.runCmd("backends"); rc != 0 || c.out.String() != "claude\tinstalled\n" {
		t.Fatalf("rc=%d out=%q", rc, c.out.String())
	}
	if strings.Contains(c.out.String(), "\x1b") {
		t.Fatal("ANSI in output")
	}
}

func modesOut(t *testing.T, cfg string, args ...string) (int, string) {
	c := listEnv(t, cfg, found(nil))
	rc := c.runCmd(append([]string{"modes"}, args...)...)
	return rc, c.out.String()
}

func TestModesOrder(t *testing.T) {
	rc, out := modesOut(t, "", "claude")
	if rc != 0 || out != "manual\nacceptEdits\nplan\nauto\n" {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
	rc, out = modesOut(t, "[default_mode]\nclaude = \"plan\"\n", "claude")
	if rc != 0 || out != "plan\nmanual\nacceptEdits\nauto\n" {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
}

func TestModesDangerous(t *testing.T) {
	rc, out := modesOut(t, "allow_dangerous_modes = true\n", "claude")
	if rc != 0 || out != "manual\nacceptEdits\nplan\nauto\nbypassPermissions\n" {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
	rc, out = modesOut(t, "allow_dangerous_modes = true\n[default_mode]\nclaude = \"bypassPermissions\"\n", "claude")
	if rc != 0 || out != "bypassPermissions\nmanual\nacceptEdits\nplan\nauto\n" {
		t.Fatalf("allowed dangerous default: rc=%d out=%q", rc, out)
	}
}

func TestModesInvalidDefaultIgnored(t *testing.T) {
	for _, cfg := range []string{
		"[default_mode]\nclaude = \"nope\"\n",
		"[default_mode]\nclaude = \"bypassPermissions\"\n", // dangerous, not allowed
	} {
		rc, out := modesOut(t, cfg, "claude")
		if rc != 0 || out != "manual\nacceptEdits\nplan\nauto\n" {
			t.Fatalf("cfg=%q rc=%d out=%q", cfg, rc, out)
		}
	}
}

func TestModesUsageErrors(t *testing.T) {
	if rc, _ := modesOut(t, "", "nosuch"); rc != 2 {
		t.Fatalf("unknown backend rc=%d", rc)
	}
	if rc, _ := modesOut(t, ""); rc != 2 {
		t.Fatalf("missing arg rc=%d", rc)
	}
	if rc, _ := modesOut(t, "", "claude", "extra"); rc != 2 {
		t.Fatalf("extra arg rc=%d", rc)
	}
}
