// Package session stores one conversation id per (folder, backend).
package session

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Folder returns the conversation folder for cwd: the git repo root if a
// ".git" entry (directory or file) is found walking up, else the physical
// cwd. Symlinks are resolved. Git is never spawned.
func Folder(cwd string) (string, error) {
	phys, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", err
	}
	phys = filepath.Clean(phys)
	for d := phys; ; {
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

// Key is hex(sha256(folder)) + "-" + backend.
func Key(folder, backend string) string {
	sum := sha256.Sum256([]byte(folder))
	return hex.EncodeToString(sum[:]) + "-" + backend
}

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
