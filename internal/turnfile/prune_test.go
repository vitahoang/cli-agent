package turnfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPruneStaleRemovesDeadShellsFolders(t *testing.T) {
	root := t.TempDir()
	mk := func(name string) string {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "out"), []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	dead := mk("100-pts_3")
	deadNoTTY := mk("101")
	live := mk("200-pts_4")
	mine := mk("300-pts_5") // the caller's own folder, even if its pid looks dead
	other := mk("notapid")
	file := filepath.Join(root, "400-pts_9")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	link := filepath.Join(root, "500-pts_1")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	PruneStale(root, mine, func(pid int) bool { return pid == 200 })
	for _, p := range []string{dead, deadNoTTY} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived", p)
		}
	}
	for _, p := range []string{live, mine, other, file, link, target} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s removed: %v", p, err)
		}
	}
}

func TestPruneStaleMissingRootIsFine(t *testing.T) {
	PruneStale(filepath.Join(t.TempDir(), "nope"), "", func(int) bool { return false })
}
