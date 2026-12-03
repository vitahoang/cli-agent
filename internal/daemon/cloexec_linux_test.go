package daemon

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCloexecInherited(t *testing.T) {
	for name, f := range map[string]func(){"close_range": cloexecInherited, "proc walk": func() { cloexecListed("/proc/self/fd") }} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := unix.FcntlInt(w.Fd(), unix.F_SETFD, 0); err != nil {
			t.Fatal(err)
		}
		f()
		flags, err := unix.FcntlInt(w.Fd(), unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Errorf("%s: fd not close-on-exec (flags %d, %v)", name, flags, err)
		}
		r.Close()
		w.Close()
	}
}
