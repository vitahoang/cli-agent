package turnfile

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// PruneStale removes the turn folders under root (the "turns" directory)
// whose shell is gone, like envtab.Prune does for tab files: a folder is named
// "<shell pid>" or "<shell pid>-<tty>" (TabDir), and it goes when alive(pid)
// is false. keep (a full path, the caller's own folder) is never removed.
// Only real directories with such a name are touched: a symlink, a file or
// anything else is left alone.
func PruneStale(root, keep string, alive func(pid int) bool) {
	ents, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range ents {
		path := filepath.Join(root, e.Name())
		if !e.IsDir() || path == keep { // (IsDir is false for a symlink)
			continue
		}
		pidS, _, _ := strings.Cut(e.Name(), "-")
		pid, err := strconv.Atoi(pidS)
		if err != nil || pid <= 0 || strconv.Itoa(pid) != pidS || alive(pid) {
			continue
		}
		_ = os.RemoveAll(path)
	}
}
