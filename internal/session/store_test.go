package session

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFolderSubdirOfRepoSameKey(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, ".git"), 0o755)
	sub := filepath.Join(root, "a", "b")
	os.MkdirAll(sub, 0o755)
	f1, err := Folder(root, "")
	if err != nil {
		t.Fatal(err)
	}
	f2, _ := Folder(sub, "")
	if f1 != f2 || Key(f1, "claude") != Key(f2, "claude") {
		t.Fatalf("got %q vs %q", f1, f2)
	}
}

func TestFolderGitFileCountsAsRepo(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: /x\n"), 0o644)
	sub := filepath.Join(root, "s")
	os.Mkdir(sub, 0o755)
	f, _ := Folder(sub, "")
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
	f1, _ := Folder(d, "")
	f2, _ := Folder(link, "")
	if f1 != f2 {
		t.Fatalf("symlink key differs: %q vs %q", f1, f2)
	}
}

func TestFolderSymlinkIntoRepo(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, ".git"), 0o755)
	link := filepath.Join(t.TempDir(), "l")
	os.Symlink(root, link)
	f1, _ := Folder(root, "")
	f2, _ := Folder(link, "")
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
	if runtime.GOOS == "windows" {
		t.Skip("the linux cases use POSIX absolute paths, which Windows does not treat as absolute")
	}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := DefaultDir(env(map[string]string{"XDG_STATE_HOME": "/s"}), "linux", "/h"); got != filepath.Join("/s", "cli-agent", "sessions") {
		t.Fatal(got)
	}
	if got := DefaultDir(env(nil), "linux", "/h"); got != filepath.Join("/h", ".local", "state", "cli-agent", "sessions") {
		t.Fatal(got)
	}
	if got := DefaultDir(env(map[string]string{"LOCALAPPDATA": "/L"}), "windows", "/h"); got != filepath.Join("/L", "cli-agent", "sessions") {
		t.Fatal(got)
	}
}

func TestValidBackend(t *testing.T) {
	for _, ok := range []string{"claude", "codex", "a1", "my-backend_2", "0x"} {
		if err := ValidBackend(ok); err != nil {
			t.Errorf("%q should be valid: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "../x", "../../etc/passwd", "a/b", "A", "-x", "_x", "a b", "a.b", "x\n", "é"} {
		if err := ValidBackend(bad); err == nil {
			t.Errorf("%q should be invalid", bad)
		}
	}
}

func TestFolderHomeGitNotARepoRoot(t *testing.T) {
	home := t.TempDir()
	home, _ = filepath.EvalSymlinks(home)
	os.Mkdir(filepath.Join(home, ".git"), 0o755)
	sub := filepath.Join(home, "a", "b")
	os.MkdirAll(sub, 0o755)
	f, err := Folder(sub, home)
	if err != nil || f != sub {
		t.Fatalf("got %q %v want %q", f, err, sub)
	}
	f, err = Folder(home, home)
	if err != nil || f != home {
		t.Fatalf("home itself: got %q %v want %q", f, err, home)
	}
	// a real repo below home still wins
	repo := filepath.Join(home, "r")
	os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	os.MkdirAll(filepath.Join(repo, "x"), 0o755)
	if f, _ := Folder(filepath.Join(repo, "x"), home); f != repo {
		t.Fatalf("got %q want %q", f, repo)
	}
}

func TestFolderHomeViaSymlink(t *testing.T) {
	real := t.TempDir()
	real, _ = filepath.EvalSymlinks(real)
	os.Mkdir(filepath.Join(real, ".git"), 0o755)
	os.MkdirAll(filepath.Join(real, "a"), 0o755)
	link := filepath.Join(t.TempDir(), "homelink")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	f, err := Folder(filepath.Join(link, "a"), link+"/")
	if err != nil || f != filepath.Join(real, "a") {
		t.Fatalf("got %q %v", f, err)
	}
}

func TestPutRejectsBadIDs(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "sessions"))
	for _, id := range []string{"", "a b", "a\nb", "a\tb", "a\x00b", "a\x1b[2J", " x", "x\r", "a\u0085b"} {
		if err := s.Put("k", id); err == nil {
			t.Errorf("id %q should be rejected", id)
		}
	}
	if _, ok, _ := s.Get("k"); ok {
		t.Fatal("rejected id was stored")
	}
	if err := s.Put("k", strings.Repeat("a", 36)); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultDirIgnoresRelativeXDG(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := DefaultDir(env(map[string]string{"XDG_STATE_HOME": "rel/state"}), "linux", "/h"); got != filepath.Join("/h", ".local", "state", "cli-agent", "sessions") {
		t.Fatal(got)
	}
}

func TestGetwdSelection(t *testing.T) {
	osCalls, sysCalls := 0, 0
	osG := func() (string, error) { osCalls++; return "os", nil }
	sysG := func() (string, error) { sysCalls++; return "sys", nil }
	for goos, want := range map[string]string{"linux": "os", "darwin": "sys", "windows": "sys", "freebsd": "os"} {
		if got, _ := getwdFor(goos, osG, sysG); got != want {
			t.Errorf("%s: got %q want %q", goos, got, want)
		}
	}
	if osCalls != 2 || sysCalls != 2 {
		t.Errorf("calls os=%d sys=%d", osCalls, sysCalls)
	}
}
