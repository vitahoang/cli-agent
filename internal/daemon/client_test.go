//go:build !windows

package daemon

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	if line := <-got; !strings.Contains(line, `"env":["A=1"]`) || !strings.Contains(line, `"v":3`) {
		t.Fatalf("request %q", line)
	}
}

// fakeDaemon serves one ask on a fresh socket by writing frames, with a
// pause before each frame whose text is a duration ("5s").
func fakeDaemon(t *testing.T, frames ...string) string {
	t.Helper()
	sock := filepath.Join(shortDir(t), "c.sock")
	ln, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = bufio.NewReader(c).ReadString('\n')
		for _, f := range frames {
			if d, err := time.ParseDuration(f); err == nil {
				time.Sleep(d)
				continue
			}
			c.Write([]byte(f + "\n"))
		}
	}()
	return sock
}

// The usage event and the queued frame reach the handler; accepted carries
// the turn id.
func TestClientQueuedUsageAndTurn(t *testing.T) {
	sock := fakeDaemon(t, `{"queued":true}`, `{"accepted":true,"turn":7}`, `{"sent":true}`,
		`{"event":{"kind":"usage","cache_read":10,"cache_write":3}}`, `{"event":{"kind":"done"}}`, `{"end":{"ok":true}}`)
	var got []string
	var evs []event.Event
	end, err := Client{Socket: sock}.Ask(context.Background(), Request{Op: OpAsk, Key: "k"}, AskHandler{
		Queued:   func() { got = append(got, "queued") },
		Accepted: func(turn uint64) { got = append(got, fmt.Sprintf("accepted %d", turn)) },
		Sent:     func() { got = append(got, "sent") },
		Event:    func(e event.Event) { evs = append(evs, e) },
	})
	if err != nil || !end.OK {
		t.Fatalf("end=%+v err=%v", end, err)
	}
	if strings.Join(got, ",") != "queued,accepted 7,sent" || len(evs) != 2 || evs[0] != (event.Usage{CacheRead: 10, CacheWrite: 3}) {
		t.Fatalf("frames %v evs %v", got, evs)
	}
}

// A daemon that answers queued and only accepts 5 s later is not wedged:
// the accept timeout covers the first frame only.
func TestClientQueuedIsNotWedged(t *testing.T) {
	if testing.Short() {
		t.Skip("waits 5 s")
	}
	sock := fakeDaemon(t, `{"queued":true}`, "5s", `{"accepted":true,"turn":1}`, `{"event":{"kind":"done"}}`, `{"end":{"ok":true}}`)
	accepted := false
	end, err := Client{Socket: sock, AcceptTimeout: 300 * time.Millisecond}.Ask(context.Background(),
		Request{Op: OpAsk, Key: "k"}, AskHandler{Accepted: func(uint64) { accepted = true }})
	if err != nil || !end.OK || !accepted {
		t.Fatalf("end=%+v err=%v accepted=%v", end, err, accepted)
	}
}

// Without any first frame the daemon is wedged.
func TestClientNoFirstFrameIsWedged(t *testing.T) {
	sock := fakeDaemon(t, "1s", `{"queued":true}`)
	_, err := Client{Socket: sock, AcceptTimeout: 200 * time.Millisecond}.Ask(context.Background(),
		Request{Op: OpAsk, Key: "k"}, AskHandler{})
	if !errors.Is(err, ErrNotAccepted) {
		t.Fatalf("err=%v", err)
	}
}
