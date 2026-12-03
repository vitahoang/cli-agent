//go:build !linux && !windows

package daemon

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// cloexecInherited marks every descriptor >= 3 close-on-exec (see the
// Linux version), walking /dev/fd.
func cloexecInherited() {
	d, err := os.Open("/dev/fd")
	if err != nil {
		return
	}
	names, _ := d.Readdirnames(-1)
	d.Close()
	for _, n := range names {
		if fd, err := strconv.Atoi(n); err == nil && fd >= 3 {
			unix.CloseOnExec(fd)
		}
	}
}
