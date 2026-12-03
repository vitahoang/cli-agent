package daemon

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// cloexecInherited marks every descriptor >= 3 close-on-exec, so nothing
// the daemon inherited from the shell that started it (a pipe, a pty, a
// socket opened without O_CLOEXEC) reaches the backends it spawns. Go
// passes only 0-2 (and ExtraFiles) on purpose, but it never touches
// inherited descriptors. close_range(2) needs Linux 5.11; older kernels
// take the /proc/self/fd walk.
func cloexecInherited() {
	if unix.CloseRange(3, ^uint(0), unix.CLOSE_RANGE_CLOEXEC) == nil {
		return
	}
	cloexecListed("/proc/self/fd")
}

func cloexecListed(dir string) {
	d, err := os.Open(dir)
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
