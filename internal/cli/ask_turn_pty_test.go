//go:build linux

package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The notification reaches a real terminal device without making it the
// controlling terminal.
func TestTurnNotifyToAPty(t *testing.T) {
	master, slave := ptyPair(t)
	a := newAskEnv(t)
	os.WriteFile(a.cfg, []byte("[render]\nnotify = \"on\"\n"), 0o600)
	dir := filepath.Join(t.TempDir(), "turn")
	detachWhileRunning(t, dir, true)
	// the pty drain in ptyPair would eat the bytes: take over reading
	_ = master.SetReadDeadline(time.Now())
	time.Sleep(20 * time.Millisecond)
	_ = master.SetReadDeadline(time.Time{})
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 256)
		n, _ := master.Read(buf)
		got <- string(buf[:n])
	}()
	if rc := a.run(turnArgs(dir, "--tty", slave.Name(), "--", "hi")...); rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, a.err.String())
	}
	select {
	case s := <-got:
		if s != oscReady {
			t.Fatalf("pty got %q", s)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("nothing arrived on the pty")
	}
}
