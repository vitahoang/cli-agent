package keymap

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

// fakeEnv answers the two commands from testdata and counts the calls.
type fakeEnv struct {
	goos    string
	ghostty bool
	calls   []string
	t       *testing.T
}

func (f *fakeEnv) env() Env {
	return Env{
		GOOS: f.goos,
		Now:  func() time.Time { return t0 },
		LookPath: func(name string) (string, error) {
			if name == "ghostty" && f.ghostty {
				return "/usr/bin/ghostty", nil
			}
			return "", errors.New("not found")
		},
		Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			f.calls = append(f.calls, name+" "+strings.Join(args, " "))
			switch {
			case strings.HasSuffix(name, "ghostty"):
				return readTestdata(f.t, "ghostty_prefixes.txt"), nil
			case name == "defaults":
				return readTestdata(f.t, "macos_ctrl_space_enabled.plist"), nil
			}
			return nil, errors.New("unexpected " + name)
		},
	}
}

func TestScanSources(t *testing.T) {
	f := &fakeEnv{goos: "linux", ghostty: false, t: t}
	r := Scan(context.Background(), "zsh", "", f.env())
	if len(f.calls) != 0 || len(r.Sources) != 0 || r.Signature != "none" {
		t.Errorf("linux without ghostty must run nothing: %v %+v", f.calls, r)
	}

	f = &fakeEnv{goos: "linux", ghostty: true, t: t}
	r = Scan(context.Background(), "zsh", "", f.env())
	if len(f.calls) != 1 || !strings.Contains(f.calls[0], "+list-keybinds") || strings.Join(r.Sources, ",") != "Ghostty" {
		t.Errorf("%v %+v", f.calls, r)
	}
	if len(r.Conflicts) == 0 || r.Signature == "none" || r.Keys != DefaultKeys || !r.ScannedAt.Equal(t0) {
		t.Errorf("%+v", r)
	}

	f = &fakeEnv{goos: "darwin", ghostty: true, t: t}
	r = Scan(context.Background(), "zsh", "toggle=^@ mode=^[[Z backend=^[a newline=^[^M", f.env())
	if strings.Join(r.Sources, ",") != "Ghostty,macOS" {
		t.Errorf("%+v", r)
	}
	if !strings.HasPrefix(f.calls[1], "defaults export com.apple.symbolichotkeys -") {
		t.Errorf("%v", f.calls)
	}
}

func TestScanCommandFailureIsRecorded(t *testing.T) {
	e := Env{GOOS: "darwin", Now: func() time.Time { return t0 },
		LookPath: func(string) (string, error) { return "", errors.New("no") },
		Run:      func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("boom") }}
	r := Scan(context.Background(), "zsh", "", e)
	if len(r.Errors) != 1 || !strings.Contains(r.Errors[0], "macOS") || len(r.Sources) != 0 {
		t.Errorf("%+v", r)
	}
}

func TestCacheRoundTripAndModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix file modes")
	}
	dir := filepath.Join(t.TempDir(), "state")
	f := &fakeEnv{goos: "darwin", ghostty: true, t: t}
	r := Scan(context.Background(), "zsh", "", f.env())
	if err := WriteCache(dir, "zsh", r); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"keymap.json", "keymap.sig"} {
		st, err := os.Stat(filepath.Join(dir, n))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", n, st, err)
		}
	}
	sig, _ := os.ReadFile(filepath.Join(dir, "keymap.sig"))
	if string(sig) != r.Signature+"\n" {
		t.Errorf("sig file %q", sig)
	}
	got, err := ReadCache(dir, "zsh")
	if err != nil || got.Signature != r.Signature || len(got.Conflicts) != len(r.Conflicts) || !got.ScannedAt.Equal(t0) {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := ReadCache(t.TempDir(), "zsh"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing cache: %v", err)
	}
}

// A key we cannot read is reported in the result, and the keys we can read
// are still checked: no fall back to the defaults.
func TestScanSkipsAnUnreadableKey(t *testing.T) {
	f := &fakeEnv{goos: "linux", ghostty: true, t: t}
	r := Scan(context.Background(), "zsh", "toggle=^@ mode=^[[1;5C", f.env())
	if len(r.Skipped) != 1 || !strings.HasPrefix(r.Skipped[0], "mode: ") || len(r.Errors) != 0 {
		t.Fatalf("%+v", r)
	}
	if len(r.Conflicts) != 1 || r.Conflicts[0].Action != "toggle" {
		t.Errorf("only the readable key is checked: %+v", r.Conflicts)
	}
	if r.Skipped == nil || Scan(context.Background(), "zsh", "", f.env()).Skipped == nil {
		t.Error("Skipped must be an empty list, never null")
	}
}

// Scanning for zsh and then bash leaves both caches (and both signatures)
// as they were; zsh keeps its original file names.
func TestCachesPerShellDoNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	f := &fakeEnv{goos: "linux", ghostty: true, t: t}
	e := f.env()
	if ran, err := Refresh(context.Background(), dir, "zsh", "", e); !ran || err != nil {
		t.Fatal(ran, err)
	}
	// bash's keys, in bash's notation: ctrl+space is taken in Ghostty
	bashKeys := `toggle=\C-@ mode=\e[Z`
	if ran, err := Refresh(context.Background(), dir, "bash", bashKeys, e); !ran || err != nil {
		t.Fatal(ran, err)
	}
	for _, n := range []string{"keymap.json", "keymap.sig", "keymap-bash.json", "keymap-bash.sig"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
	z, err := ReadCache(dir, "zsh")
	if err != nil || z.Keys != DefaultKeys {
		t.Errorf("zsh cache was overwritten: %+v %v", z, err)
	}
	b, err := ReadCache(dir, "bash")
	if err != nil || b.Keys != bashKeys {
		t.Errorf("bash cache: %+v %v", b, err)
	}
	// each is fresh for its own keys, and neither invalidates the other
	if ran, _ := Refresh(context.Background(), dir, "zsh", "", e); ran {
		t.Error("zsh rescanned after bash scanned")
	}
	if ran, _ := Refresh(context.Background(), dir, "bash", bashKeys, e); ran {
		t.Error("bash rescanned")
	}
	// an unknown shell is zsh's
	if ran, _ := Refresh(context.Background(), dir, "tcsh", "", e); ran {
		t.Error("unknown shell did not share zsh's cache")
	}
}

func TestRefreshRunsAtMostOncePerDay(t *testing.T) {
	dir := t.TempDir()
	f := &fakeEnv{goos: "linux", ghostty: true, t: t}
	e := f.env()
	if ran, err := Refresh(context.Background(), dir, "zsh", "", e); !ran || err != nil {
		t.Fatalf("first: %v %v", ran, err)
	}
	now := t0.Add(23 * time.Hour)
	e.Now = func() time.Time { return now }
	if ran, _ := Refresh(context.Background(), dir, "zsh", "", e); ran {
		t.Error("rescanned within a day")
	}
	now = t0.Add(25 * time.Hour)
	if ran, _ := Refresh(context.Background(), dir, "zsh", "", e); !ran {
		t.Error("stale cache not rescanned")
	}
	// the user changed a key: the cached answer no longer describes it
	if ran, _ := Refresh(context.Background(), dir, "zsh", "toggle=^X mode=^[[Z backend=^[a newline=^[^M", e); !ran {
		t.Error("changed keys not rescanned")
	}
	if len(f.calls) != 3 {
		t.Errorf("%v", f.calls)
	}
}

func TestStateDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix-style paths")
	}
	get := func(k string) string {
		if k == "XDG_STATE_HOME" {
			return "/x/state"
		}
		return ""
	}
	if d := StateDir(get, "linux", "/home/u"); d != "/x/state/cli-agent" {
		t.Error(d)
	}
	if d := StateDir(func(string) string { return "" }, "linux", "/home/u"); d != "/home/u/.local/state/cli-agent" {
		t.Error(d)
	}
}
