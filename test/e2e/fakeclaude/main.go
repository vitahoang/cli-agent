// Command fakeclaude stands in for Claude Code's `claude` in the end-to-end
// tests (test/e2e/run.zsh). It speaks the subset of the headless stream-json
// protocol that cli-agent uses, in both shapes:
//
//   - cold: `claude -p ... --session-id|--resume ID` with the prompt on stdin;
//     answers once and exits.
//   - warm: the same plus `--input-format stream-json`; answers each user turn
//     on stdin, set_permission_mode and interrupt control requests, until EOF.
//
// Each answer is one text line: "ECHO <turn>: <message>", where <turn> counts
// the turns this process has answered (so a reused process says 2, 3, ...)
// and <message> is the last line of the prompt. When the prompt carries
// terminal context, " CTX<...>" follows with that context on one line.
// A message starting with "slow" streams nothing until it is interrupted.
//
// Env:
//
//	FAKE_SPAWN_LOG  append {"argv":[...],"pid":N} per start
//	FAKE_STDIN_LOG  append every stdin line (warm)
//	FAKE_STARTUP    a Go duration slept before reading stdin (MCP connect)
//	FAKE_READY_LOG  append the pid once start-up is over
//	FAKE_AUTH       what `claude auth status` reports: loggedin (default) or
//	                loggedout (JSON like the real one, exit status 1)
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

func appendTo(path, s string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(s)
}

func argAfter(flag string) string {
	i := slices.Index(os.Args, flag)
	if i < 0 || i+1 >= len(os.Args) {
		return ""
	}
	return os.Args[i+1]
}

var out = bufio.NewWriter(os.Stdout)

func emit(v any) {
	b, _ := json.Marshal(v)
	out.Write(append(b, '\n'))
	out.Flush()
}

type obj = map[string]any

func main() {
	if len(os.Args) >= 3 && os.Args[1] == "auth" && os.Args[2] == "status" {
		authStatus() // not a session: no spawn log
	}
	b, _ := json.Marshal(obj{"argv": os.Args, "pid": os.Getpid()})
	appendTo(os.Getenv("FAKE_SPAWN_LOG"), string(b)+"\n")

	sid := argAfter("--session-id")
	if sid == "" {
		sid = argAfter("--resume")
	}
	if sid == "" {
		fmt.Fprintln(os.Stderr, "fakeclaude: no session id")
		os.Exit(2)
	}
	if d, err := time.ParseDuration(os.Getenv("FAKE_STARTUP")); err == nil {
		time.Sleep(d)
	}
	appendTo(os.Getenv("FAKE_READY_LOG"), fmt.Sprintf("%d\n", os.Getpid()))

	if !slices.Contains(os.Args, "--input-format") {
		prompt, _ := io.ReadAll(os.Stdin)
		answer(sid, 1, string(prompt), nil)
		return
	}

	lines := make(chan string)
	go func() {
		r := bufio.NewReader(os.Stdin)
		for {
			l, err := r.ReadString('\n')
			if l != "" {
				appendTo(os.Getenv("FAKE_STDIN_LOG"), l)
				lines <- l
			}
			if err != nil {
				close(lines)
				return
			}
		}
	}()
	turn := 0
	for l := range lines {
		var m struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype string `json:"subtype"`
				Mode    string `json:"mode"`
			} `json:"request"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(l), &m) != nil {
			continue
		}
		switch {
		case m.Type == "control_request":
			resp := obj{}
			if m.Request.Subtype == "set_permission_mode" {
				resp["mode"] = m.Request.Mode
			}
			emit(obj{"type": "control_response", "response": obj{"subtype": "success", "request_id": m.RequestID, "response": resp}})
		case m.Type == "user":
			turn++
			answer(sid, turn, m.Message.Content, lines)
		}
	}
}

// answer streams one turn. A "slow" message waits on lines (warm) for an
// interrupt and ends the turn as interrupted.
func answer(sid string, turn int, prompt string, lines <-chan string) {
	msg := prompt
	if i := strings.LastIndex(strings.TrimRight(prompt, "\n"), "\n"); i >= 0 {
		msg = strings.TrimRight(prompt, "\n")[i+1:]
	}
	emit(obj{"type": "system", "subtype": "init", "session_id": sid, "permissionMode": "default"})
	emit(obj{"type": "stream_event", "event": obj{"type": "message_start"}, "session_id": sid})

	if strings.HasPrefix(msg, "slow") {
		for l := range lines {
			if !strings.Contains(l, `"interrupt"`) {
				continue
			}
			var m struct {
				RequestID string `json:"request_id"`
			}
			json.Unmarshal([]byte(l), &m)
			emit(obj{"type": "control_response", "response": obj{"subtype": "success", "request_id": m.RequestID, "response": obj{}}})
			emit(obj{"type": "user", "message": obj{"role": "user", "content": "[Request interrupted by user]"}, "session_id": sid})
			emit(obj{"type": "result", "subtype": "error_during_execution", "is_error": true, "session_id": sid,
				"errors": []string{"[ede_diagnostic] result_type=user"}})
			return
		}
		os.Exit(0) // stdin closed while waiting
	}

	if strings.HasPrefix(msg, "drip") {
		// 30 text lines over ~3 s, then a tool call, then 3 s of silence
		// (status line spinning), then the end of the turn.
		emit(obj{"type": "stream_event", "event": obj{"type": "content_block_start", "index": 0, "content_block": obj{"type": "text", "text": ""}}, "session_id": sid})
		for i := 1; i <= 30; i++ {
			emit(obj{"type": "stream_event", "event": obj{"type": "content_block_delta", "index": 0, "delta": obj{"type": "text_delta", "text": fmt.Sprintf("DRIP line %02d\n", i)}}, "session_id": sid})
			time.Sleep(100 * time.Millisecond)
		}
		emit(obj{"type": "stream_event", "event": obj{"type": "content_block_start", "index": 1, "content_block": obj{"type": "tool_use", "name": "Bash"}}, "session_id": sid})
		emit(obj{"type": "assistant", "message": obj{"role": "assistant", "content": []obj{{"type": "tool_use", "name": "Bash", "input": obj{"command": "echo drip-tool"}}}}, "session_id": sid})
		time.Sleep(3 * time.Second)
		emit(obj{"type": "result", "subtype": "success", "is_error": false, "session_id": sid, "result": "drip done"})
		return
	}
	text := fmt.Sprintf("ECHO %d: %s", turn, msg)
	if strings.HasPrefix(prompt, "Terminal context") {
		ctx := strings.SplitN(prompt, "\n", 3)
		if len(ctx) == 3 {
			body := ctx[2]
			if i := strings.Index(body, "\n```"); i >= 0 {
				body = body[:i]
			}
			text += " CTX<" + strings.ReplaceAll(body, "\n", "⏎") + ">"
		}
	}
	emit(obj{"type": "stream_event", "event": obj{"type": "content_block_start", "index": 0, "content_block": obj{"type": "text", "text": ""}}, "session_id": sid})
	emit(obj{"type": "stream_event", "event": obj{"type": "content_block_delta", "index": 0, "delta": obj{"type": "text_delta", "text": text}}, "session_id": sid})
	emit(obj{"type": "assistant", "message": obj{"role": "assistant", "content": []obj{{"type": "text", "text": text}}}, "session_id": sid})
	emit(obj{"type": "result", "subtype": "success", "is_error": false, "session_id": sid, "result": text})
}

// authStatus answers `claude auth status` like the real one: JSON on stdout,
// status 1 when logged out. The email is there on purpose: cli-agent must not
// show it.
func authStatus() {
	if os.Getenv("FAKE_AUTH") == "loggedout" {
		emit(obj{"loggedIn": false, "authMethod": "none"})
		os.Exit(1)
	}
	emit(obj{"loggedIn": true, "authMethod": "claude.ai", "email": "someone@example.com"})
	os.Exit(0)
}
