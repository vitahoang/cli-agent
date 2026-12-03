package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A descriptor cli-agent inherited without close-on-exec (from the shell,
// a terminal multiplexer, ...) must not reach the daemon's backends: they
// would hold it open for as long as they stay warm.
func TestDaemonBackendsDoNotInheritFDs(t *testing.T) {
	w := newWarmEnv(t, "t1")
	r, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer wr.Close()
	if _, err := unix.FcntlInt(wr.Fd(), unix.F_SETFD, 0); err != nil { // inheritable, like a shell's fd
		t.Fatal(err)
	}
	link, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(wr.Fd())))
	if err != nil {
		t.Fatal(err)
	}
	if rc := w.run("warm", "--mode", "manual"); rc != 0 {
		t.Fatalf("warm rc=%d %s", rc, w.err.String())
	}
	var pid int
	for i := 0; i < 300 && pid == 0; i++ {
		pid = w.spawnPID()
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("no backend spawned")
	}
	fds, err := filepath.Glob("/proc/" + strconv.Itoa(pid) + "/fd/*")
	if err != nil || len(fds) == 0 {
		t.Fatalf("listing fds: %v", err)
	}
	for _, fd := range fds {
		if l, _ := os.Readlink(fd); l == link {
			t.Fatalf("backend %d inherited %s as %s", pid, link, fd)
		}
	}
}
