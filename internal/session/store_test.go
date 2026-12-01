package session

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFolderSubdirOfRepoSameKey(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, ".git"), 0o755)
	sub := filepath.Join(root, "a", "b")
	os.MkdirAll(sub, 0o755)
	f1, err := Folder(root)
	if err != nil {
		t.Fatal(err)
	}
	f2, _ := Folder(sub)
	if f1 != f2 || Key(f1, "claude") != Key(f2, "claude") {
		t.Fatalf("got %q vs %q", f1, f2)
	}
}

func TestFolderGitFileCountsAsRepo(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: /x\n"), 0o644)
	sub := filepath.Join(root, "s")
	os.Mkdir(sub, 0o755)
	f, _ := Folder(sub)
	want, _ := filepath.EvalSymlinks(root)
	if f != want {
		t.Fatalf("got %q want %q", f, want)
	}
}

func TestFolderNoRepoUsesPhysicalCwd(t *testing.T) {
	d := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(d, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	f1, _ := Folder(d)
	f2, _ := Folder(link)
	if f1 != f2 {
		t.Fatalf("symlink key differs: %q vs %q", f1, f2)
	}
}

func TestFolderSymlinkIntoRepo(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, ".git"), 0o755)
	link := filepath.Join(t.TempDir(), "l")
	os.Symlink(root, link)
	f1, _ := Folder(root)
	f2, _ := Folder(link)
	if f1 != f2 {
		t.Fatalf("%q vs %q", f1, f2)
	}
}

func TestKeyBackendsDiffer(t *testing.T) {
	if Key("/x", "claude") == Key("/x", "codex") {
		t.Fatal("same key for different backends")
	}
	if Key("/x", "claude") == Key("/y", "claude") {
		t.Fatal("same key for different folders")
	}
}

func TestPutGetDelete(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "sessions"))
	if _, ok, err := s.Get("k"); ok || err != nil {
		t.Fatalf("empty get: %v %v", ok, err)
	}
	if err := s.Put("k", "abc"); err != nil {
		t.Fatal(err)
	}
	id, ok, err := s.Get("k")
	if err != nil || !ok || id != "abc" {
		t.Fatalf("got %q %v %v", id, ok, err)
	}
	if err := s.Put("k", "def"); err != nil {
		t.Fatal(err)
	}
	if id, _, _ := s.Get("k"); id != "def" {
		t.Fatalf("overwrite: %q", id)
	}
	if err := s.Delete("k"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Get("k"); ok {
		t.Fatal("still present")
	}
	if err := s.Delete("k"); err != nil {
		t.Fatalf("delete missing should be nil: %v", err)
	}
}

func TestModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	dir := filepath.Join(t.TempDir(), "sessions")
	s := New(dir)
	s.Put("k", "abc")
	fi, _ := os.Stat(filepath.Join(dir, "k"))
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", fi.Mode().Perm())
	}
	di, _ := os.Stat(dir)
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", di.Mode().Perm())
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Fatalf("temp files left behind: %v", ents)
	}
}

func TestDefaultDir(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := DefaultDir(env(map[string]string{"XDG_STATE_HOME": "/s"}), "linux", "/h"); got != "/s/cli-agent/sessions" {
		t.Fatal(got)
	}
	if got := DefaultDir(env(nil), "linux", "/h"); got != "/h/.local/state/cli-agent/sessions" {
		t.Fatal(got)
	}
	if got := DefaultDir(env(map[string]string{"LOCALAPPDATA": "/L"}), "windows", "/h"); got != "/L/cli-agent/sessions" {
		t.Fatal(got)
	}
}
