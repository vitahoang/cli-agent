//go:build !windows

package daemon

import (
	"bufio"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vitahoang/cli-agent/internal/event"
)

func TestClientIgnoresUnknownFramesAndSendsEnv(t *testing.T) {
	sock := filepath.Join(shortDir(t), "c.sock")
	ln, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		line, _ := bufio.NewReader(c).ReadString('\n')
		got <- line
		for _, f := range []string{
			`{"accepted":true}`,
			`{"event":{"kind":"hologram","text":"?"}}`,
			`{"surprise":1}`,
			`{"event":{"kind":"text","text":"hi","future":1}}`,
			`{"end":{"ok":true,"session_id":"s","extra":2}}`,
		} {
			c.Write([]byte(f + "\n"))
		}
	}()
	var evs []event.Event
	end, err := Client{Socket: sock}.Ask(context.Background(),
		Request{Op: OpAsk, Key: "k", Env: []string{"A=1"}}, AskHandler{Event: func(e event.Event) { evs = append(evs, e) }})
	if err != nil || !end.OK || end.SessionID != "s" || len(evs) != 1 || evs[0] != (event.Text{S: "hi"}) {
		t.Fatalf("end=%+v err=%v evs=%v", end, err, evs)
	}
	if line := <-got; !strings.Contains(line, `"env":["A=1"]`) || !strings.Contains(line, `"v":2`) {
		t.Fatalf("request %q", line)
	}
}
