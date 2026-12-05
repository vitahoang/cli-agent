package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// A warm fake `claude` (stream-json on stdin/stdout), a copy of the daemon
// package's fake. Env: FAKE_SPAWN_LOG, FAKE_STDIN_LOG, FAKE_STARTUP,
// FAKE_MARK (logged per spawn), FAKE_SETMODE ("" success; "fail:<m1>|<m2>"
// an error response for those modes; "silent" none), FAKE_WARM_TURNS ("t1,t2" per-turn plans; ';' separates per-spawn plans;
// kinds t1 t2 slow ignore die unknown error notlogged hold (t1 once the file FAKE_RELEASE exists); a spawn plan "inuse"
// exits at start-up like claude given an existing --session-id), FAKE_FIXDIR, FAKE_READY.

const warmFixRel = "../backend/claude/testdata/"

// fixDir is absolute in the fake (it runs in the request's cwd).
func warmFixDir() string {
	if d := os.Getenv("FAKE_FIXDIR"); d != "" {
		return d + "/"
	}
	return warmFixRel
}

func wAppendLine(path, line string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	f.WriteString(line)
	f.Close()
}

func wCountLines(path string) int {
	b, _ := os.ReadFile(path)
	return strings.Count(string(b), "\n")
}

func wPick(list, sep string, n int) string {
	items := strings.Split(list, sep)
	if n >= len(items) {
		n = len(items) - 1
	}
	return items[n]
}

// wChunks splits a fixture after every result line.
func wChunks(name string) []string {
	b, err := os.ReadFile(warmFixDir() + name)
	if err != nil {
		panic(err)
	}
	var out []string
	var cur strings.Builder
	for _, l := range strings.SplitAfter(string(b), "\n") {
		cur.WriteString(l)
		if strings.Contains(l, `"type":"result"`) {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	return out
}

// wSplitAt splits a fixture before its first line containing marker.
func wSplitAt(name, marker string) (string, string) {
	b, err := os.ReadFile(warmFixDir() + name)
	if err != nil {
		panic(err)
	}
	s := string(b)
	i := strings.Index(s, marker)
	i = strings.LastIndex(s[:i], "\n") + 1
	return s[:i], s[i:]
}

type wCtlMsg struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
	Request   struct {
		Subtype string `json:"subtype"`
		Mode    string `json:"mode"`
	} `json:"request"`
}

// wFixSID is the session id the warm fixtures report.
const wFixSID = "be6e4af9-1eaf-4869-870e-f278f0bcb6fa"

func wArgAfter(flag string) string {
	for i, a := range os.Args {
		if a == flag && i+1 < len(os.Args) {
			return os.Args[i+1]
		}
	}
	return ""
}

func wFakeWarm() {
	spawnLog := os.Getenv("FAKE_SPAWN_LOG")
	n := wCountLines(spawnLog)
	cwd, _ := os.Getwd()
	b, _ := json.Marshal(map[string]any{"argv": os.Args, "pid": os.Getpid(), "mark": os.Getenv("FAKE_MARK"),
		"cwd": cwd, "in_turn": os.Getenv("CLI_AGENT_IN_TURN")})
	wAppendLine(spawnLog, string(b)+"\n")
	if d, err := time.ParseDuration(os.Getenv("FAKE_STARTUP")); err == nil {
		time.Sleep(d)
	}
	plan := strings.Split(wPick(os.Getenv("FAKE_WARM_TURNS"), ";", n), ",")
	if plan[0] == "inuse" {
		fmt.Fprintf(os.Stderr, "Error: Session ID %s is already in use.\n", wArgAfter("--session-id"))
		os.Exit(1)
	}
	twoTurns := wChunks("warm_two_turns.jsonl")
	intHead, intTail := wSplitAt("warm_interrupt.jsonl", `"type":"control_response"`)

	lines := make(chan string)
	go func() {
		r := bufio.NewReader(os.Stdin)
		for {
			l, err := r.ReadString('\n')
			if l != "" {
				wAppendLine(os.Getenv("FAKE_STDIN_LOG"), l)
				lines <- l
			}
			if err != nil {
				close(lines)
				return
			}
		}
	}()
	out := os.Stdout
	// next returns the next stdin line, answering mode changes; ok=false at EOF.
	next := func() (wCtlMsg, bool) {
		for l := range lines {
			var m wCtlMsg
			_ = json.Unmarshal([]byte(l), &m)
			if m.Type == "control_request" && m.Request.Subtype == "set_permission_mode" {
				setMode := os.Getenv("FAKE_SETMODE")
				if setMode == "silent" {
					continue
				}
				out.WriteString(`{"type":"system","subtype":"status","status":null}` + "\n")
				failing := strings.Split(strings.TrimPrefix(setMode, "fail:"), "|")
				if strings.HasPrefix(setMode, "fail:") && slices.Contains(failing, m.Request.Mode) {
					fmt.Fprintf(out, `{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"Cannot set permission mode to %s because the session was not launched with --dangerously-skip-permissions","error_code":"bypass_not_launched"}}`+"\n",
						m.RequestID, m.Request.Mode)
					continue
				}
				fmt.Fprintf(out, `{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"mode":%q}}}`+"\n",
					m.RequestID, m.Request.Mode)
				continue
			}
			return m, true
		}
		return wCtlMsg{}, false
	}
	turn := 0
	for {
		m, ok := next()
		if !ok {
			os.Exit(0)
		}
		if m.Type != "user" {
			continue // a stray interrupt between turns
		}
		switch kind := wPick(strings.Join(plan, ","), ",", turn); kind {
		case "t1":
			out.WriteString(twoTurns[0])
		case "t2":
			out.WriteString(twoTurns[1])
		case "error", "notlogged":
			msg := "API Error: 500 Internal server error"
			if kind == "notlogged" {
				msg = "Not logged in · Please run /login"
			}
			fmt.Fprintf(out, `{"type":"system","subtype":"init","session_id":%q,"permissionMode":"default"}`+"\n", wFixSID)
			fmt.Fprintf(out, `{"type":"result","subtype":"success","is_error":true,"session_id":%q,"result":%q}`+"\n", wFixSID, msg)
		case "unknown":
			b, _ := os.ReadFile(warmFixDir() + "error.jsonl")
			out.Write(b)
		case "die":
			head := strings.SplitAfterN(twoTurns[0], "\n", 6)
			out.WriteString(strings.Join(head[:5], ""))
			fmt.Fprint(os.Stderr, "boom")
			os.Exit(3)
		case "hold":
			// like t1, once the file FAKE_RELEASE exists
			if rf := os.Getenv("FAKE_READY"); rf != "" {
				os.WriteFile(rf, []byte("1"), 0o644)
			}
			for {
				if _, err := os.Stat(os.Getenv("FAKE_RELEASE")); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			out.WriteString(twoTurns[0])
		case "slow", "ignore":
			if rf := os.Getenv("FAKE_READY"); rf != "" {
				os.WriteFile(rf, []byte("1"), 0o644)
			}
			out.WriteString(intHead)
			for {
				m, ok := next()
				if !ok {
					os.Exit(0)
				}
				if kind == "slow" && m.Type == "control_request" && m.Request.Subtype == "interrupt" {
					out.WriteString(intTail)
					break
				}
			}
		default:
			fmt.Fprintln(os.Stderr, "fake: unknown turn kind", kind)
			os.Exit(97)
		}
		turn++
	}
}
