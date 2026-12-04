//go:build !windows

package daemon

import (
	"bufio"
	"errors"
	"path/filepath"
	"testing"
)

func probeWith(t *testing.T, reply string) (ProbeResult, error) {
	t.Helper()
	sock := filepath.Join(shortDir(t), "p.sock")
	ln, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = bufio.NewReader(c).ReadString('\n')
		c.Write([]byte(reply + "\n"))
	}()
	return Client{Socket: sock}.Probe()
}

func TestProbeReportsDaemonVersion(t *testing.T) {
	r, err := probeWith(t, `{"status":{"processes":[{"key":"k"}]}}`+"\n"+`{"end":{"ok":true}}`)
	if err != nil || r.Version != Version || r.Processes != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	r, err = probeWith(t, `{"end":{"ok":false,"reason":"version","v":7}}`)
	if err != nil || r.Version != 7 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestProbeNotRunning(t *testing.T) {
	_, err := Client{Socket: filepath.Join(shortDir(t), "none.sock")}.Probe()
	if !errors.Is(err, ErrConnection) {
		t.Fatalf("%v", err)
	}
}
