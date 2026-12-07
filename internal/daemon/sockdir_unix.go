//go:build !windows

package daemon

import (
	"fmt"
	"os"
	"syscall"
)

func verifyDir(dir string, fi os.FileInfo) error {
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a real folder", dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s is owned by uid %d", dir, st.Uid)
	}
	if fi.Mode().Perm() != 0o700 {
		return fmt.Errorf("%s has mode %o, want 0700", dir, fi.Mode().Perm())
	}
	return nil
}
