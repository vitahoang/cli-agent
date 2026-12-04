package keymap

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/vitahoang/cli-agent/internal/session"
)

// Cache file names in the state dir.
const (
	CacheFile = "keymap.json"
	SigFile   = "keymap.sig" // the signature alone, for the shell to read cheaply
)

// MaxAge is how long a scan stays fresh.
const MaxAge = 24 * time.Hour

// Env is what the scan touches outside this package, replaceable in tests.
type Env struct {
	GOOS     string
	Now      func() time.Time
	LookPath func(string) (string, error)
	Run      func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// RealEnv runs the real commands, each limited to five seconds.
func RealEnv() Env {
	return Env{
		GOOS:     runtime.GOOS,
		Now:      time.Now,
		LookPath: exec.LookPath,
		Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			return exec.CommandContext(ctx, name, args...).Output()
		},
	}
}

// Result is one scan, and the content of keymap.json.
type Result struct {
	ScannedAt time.Time  `json:"scanned_at"`
	Keys      string     `json:"keys"`      // the CLI_AGENT_KEYS it was computed for
	Sources   []string   `json:"sources"`   // what was actually read
	Errors    []string   `json:"errors"`    // sources that failed
	Conflicts []Conflict `json:"conflicts"` // never null
	Signature string     `json:"signature"`
}

// Scan reads Ghostty's bindings (only if the ghostty binary exists) and, on
// darwin, the macOS shortcuts, and diffs them against keys (the plugin's
// CLI_AGENT_KEYS; empty means the defaults).
func Scan(ctx context.Context, keys string, e Env) Result {
	if keys == "" {
		keys = DefaultKeys
	}
	r := Result{ScannedAt: e.Now(), Keys: keys, Sources: []string{}, Errors: []string{}}
	ours, err := ParseKeys(keys)
	if err != nil {
		r.Errors = append(r.Errors, "keys: "+err.Error())
		ours, _ = ParseKeys(DefaultKeys)
	}
	var ext []Binding
	if path := ghosttyPath(e); path != "" {
		if out, err := e.Run(ctx, path, "+list-keybinds", "--plain"); err != nil {
			r.Errors = append(r.Errors, "Ghostty: "+err.Error())
		} else {
			ext = append(ext, ParseGhostty(string(out))...)
			r.Sources = append(r.Sources, "Ghostty")
		}
	}
	if e.GOOS == "darwin" {
		out, err := e.Run(ctx, "defaults", "export", "com.apple.symbolichotkeys", "-")
		var bs []Binding
		if err == nil {
			bs, err = ParseSymbolicHotkeys(out)
		}
		if err != nil {
			r.Errors = append(r.Errors, "macOS: "+err.Error())
		} else {
			ext = append(ext, bs...)
			r.Sources = append(r.Sources, "macOS")
		}
	}
	r.Conflicts = Diff(ours, ext)
	if r.Conflicts == nil {
		r.Conflicts = []Conflict{}
	}
	r.Signature = Signature(r.Conflicts)
	return r
}

func ghosttyPath(e Env) string {
	cands := []string{"ghostty"}
	if e.GOOS == "darwin" {
		cands = append(cands, "/Applications/Ghostty.app/Contents/MacOS/ghostty")
	}
	for _, c := range cands {
		if p, err := e.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

// StateDir is cli-agent's state directory (the parent of the sessions dir).
func StateDir(getenv func(string) string, goos, home string) string {
	return filepath.Dir(session.DefaultDir(getenv, goos, home))
}

// ReadCache reads keymap.json; a missing file is os.ErrNotExist.
func ReadCache(dir string) (Result, error) {
	var r Result
	b, err := os.ReadFile(filepath.Join(dir, CacheFile))
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(b, &r)
	return r, err
}

// WriteCache writes keymap.json, then keymap.sig, both 0600 and atomically.
func WriteCache(dir string, r Result) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(dir, CacheFile), append(b, '\n')); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, SigFile), []byte(r.Signature+"\n"))
}

func writeAtomic(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Fresh reports whether a cached scan still answers for keys.
func Fresh(r Result, keys string, now time.Time) bool {
	if keys == "" {
		keys = DefaultKeys
	}
	age := now.Sub(r.ScannedAt)
	return age >= 0 && age < MaxAge && r.Keys == keys
}

// Refresh scans and writes the cache unless it is fresh (less than a day old
// and computed for the same keys). ran says whether it scanned.
func Refresh(ctx context.Context, dir, keys string, e Env) (ran bool, err error) {
	if r, err := ReadCache(dir); err == nil && Fresh(r, keys, e.Now()) {
		return false, nil
	}
	return true, WriteCache(dir, Scan(ctx, keys, e))
}
