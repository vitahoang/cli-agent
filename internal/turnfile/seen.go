package turnfile

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vitahoang/cli-agent/internal/envtab"
)

const seenName = "seen"

// Seen is the logical offset of out the user has already seen (the file
// "seen", written by attach). A missing or unreadable file is 0: replay all.
func (d *Dir) Seen() int64 {
	b, err := os.ReadFile(filepath.Join(d.path, seenName))
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// SaveSeen records the logical offset the user has seen, atomically, 0600.
func (d *Dir) SaveSeen(n int64) error {
	return envtab.WriteAtomic(d.path, seenName, []byte(strconv.FormatInt(n, 10)+"\n"))
}
