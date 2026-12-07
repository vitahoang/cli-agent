package turnfile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vitahoang/cli-agent/internal/envtab"
)

const seenName = "seen"

// Seen is the logical offset of out the user has already seen, and the id of
// the turn it belongs to (the file "seen", written by attach as
// "<offset> <id>"). A missing or unreadable file is 0, 0: replay all. Pass
// both to ReadOut: an offset of another turn is not trusted.
func (d *Dir) Seen() (offset, turnID int64) {
	b, err := os.ReadFile(filepath.Join(d.path, seenName))
	if err != nil {
		return 0, 0
	}
	var off, id int64
	if n, err := fmt.Sscanf(strings.TrimSpace(string(b)), "%d %d", &off, &id); n != 2 || err != nil || off < 0 {
		return 0, 0
	}
	return off, id
}

// SaveSeen records the offset the user has seen of turn turnID, atomically, 0600.
func (d *Dir) SaveSeen(offset, turnID int64) error {
	return envtab.WriteAtomic(d.path, seenName, []byte(fmt.Sprintf("%d %d\n", offset, turnID)))
}
