// Package session stores one conversation id per key: a backend's main
// session, or a (folder, backend) pair.
package session

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"unicode"
)

// Folder returns the conversation folder for cwd: the git repo root if a
// ".git" entry (directory or file) is found walking up, else the physical
// cwd. Symlinks are resolved. Git is never spawned. The walk stops at home
// (resolved and cleaned): a "$HOME/.git" (dotfiles repo) is only a repo root
// when cwd is home itself. An empty home disables the stop.
func Folder(cwd, home string) (string, error) {
	phys, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", err
	}
	phys = filepath.Clean(phys)
	if home != "" {
		if h, err := filepath.EvalSymlinks(home); err == nil {
			home = h
		}
		home = filepath.Clean(home)
	}
	for d := phys; ; {
		if home != "" && d == home && d != phys {
			return phys, nil
		}
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return phys, nil
		}
		d = parent
	}
}

var backendRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ValidBackend rejects backend names that are unsafe in a file name (path
// traversal etc.). Callers must validate before using Key.
func ValidBackend(name string) error {
	if !backendRe.MatchString(name) {
		return fmt.Errorf("invalid backend name %q (want lowercase letters, digits, '-' or '_')", name)
	}
	return nil
}

// Getwd returns the working directory. On darwin and windows (case-insensitive
// file systems) it asks the OS directly, ignoring $PWD, so the case matches
// the file system; elsewhere it is os.Getwd.
func Getwd() (string, error) { return getwdFor(runtime.GOOS, os.Getwd, syscall.Getwd) }

func getwdFor(goos string, osGetwd, sysGetwd func() (string, error)) (string, error) {
	if goos == "darwin" || goos == "windows" {
		return sysGetwd()
	}
	return osGetwd()
}

// Key is hex(sha256(folder)) + "-" + backend.
func Key(folder, backend string) string {
	sum := sha256.Sum256([]byte(folder))
	return hex.EncodeToString(sum[:]) + "-" + backend
}

// MainKey is the key of a backend's main session (session.scope = "main"),
// shared by every shell and folder. A folder key is 64 hex digits, so the
// two never collide.
func MainKey(backend string) string { return "main-" + backend }

// DefaultDir is the session directory for the given OS.
func DefaultDir(getenv func(string) string, goos, home string) string {
	if goos == "windows" {
		base := getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(base, "cli-agent", "sessions")
	}
	base := getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(base) { // XDG: relative values must be ignored
		base = ""
	}
	if base == "" {
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "cli-agent", "sessions")
}

// Store keeps one small file per key under Dir.
type Store struct{ Dir string }

// New returns a Store rooted at dir (created lazily, mode 0700).
func New(dir string) *Store { return &Store{Dir: dir} }

func (s *Store) path(key string) string { return filepath.Join(s.Dir, key) }

// Get returns the stored id, if any.
func (s *Store) Get(key string) (string, bool, error) {
	b, err := os.ReadFile(s.path(key))
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	id := strings.TrimSpace(string(b))
	return id, id != "", nil
}

// Put atomically writes id (temp file + rename, mode 0600).
func (s *Store) Put(key, id string) error {
	if id == "" || strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return fmt.Errorf("invalid session id %q", id)
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.WriteString(id + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, s.path(key))
}

// Delete removes the entry; a missing entry is not an error.
func (s *Store) Delete(key string) error {
	err := os.Remove(s.path(key))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
