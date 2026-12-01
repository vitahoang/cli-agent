// Package claude adapts the Claude Code CLI.
//
// Importing this package (usually with a blank import) registers it in the
// backend registry.
package claude

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"

	"github.com/cli-agent/cli-agent/internal/backend"
	"github.com/cli-agent/cli-agent/internal/event"
)

// Claude is the Claude Code backend.
type Claude struct{}

// New returns the Claude backend.
func New() *Claude { return &Claude{} }

func init() { backend.Register(New()) }

func (*Claude) Name() string   { return "claude" }
func (*Claude) Binary() string { return "claude" }

func (*Claude) Modes() []backend.Mode {
	return []backend.Mode{
		{Name: "manual"}, {Name: "acceptEdits"}, {Name: "plan"}, {Name: "auto"},
		{Name: "bypassPermissions", Dangerous: true},
	}
}

func (*Claude) SessionStyle() backend.SessionStyle { return backend.Preset }

// ModeChangeOnResume is true: claude accepts --permission-mode with --resume.
func (*Claude) ModeChangeOnResume() bool { return true }

// Command returns the argv including "claude" as argv[0]. The prompt goes
// after "--" so a leading "-" is not taken as a flag.
func (*Claude) Command(req backend.Request) []string {
	sessionFlag := "--session-id"
	if req.Resume {
		sessionFlag = "--resume"
	}
	return []string{"claude", "-p", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--permission-mode", req.Mode, "--permission-prompts", "none",
		sessionFlag, req.SessionID, "--", req.Prompt}
}

// IsUnknownSession reports whether e says the resumed session does not exist.
func IsUnknownSession(e event.Error) bool {
	return strings.Contains(e.Msg, "No conversation found with session ID")
}

type streamLine struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	Event     struct {
		Type  string `json:"type"`
		Delta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
	} `json:"event"`
	Message struct {
		Content []struct {
			Type  string                     `json:"type"`
			Name  string                     `json:"name"`
			Input map[string]json.RawMessage `json:"input"`
		} `json:"content"`
	} `json:"message"`
	IsError           bool     `json:"is_error"`
	Result            string   `json:"result"`
	Errors            []string `json:"errors"`
	PermissionDenials []struct {
		ToolName string `json:"tool_name"`
	} `json:"permission_denials"`
}

// Parse converts Claude's stream-json output into events until EOF. It does
// not close out. Denials are reported once, from result.permission_denials;
// system/permission_denied events are ignored. An error result emits Error
// (then Denied if any) and no Done; a successful result emits Denied (if any)
// then Done.
func (*Claude) Parse(r io.Reader, out chan<- event.Event) error {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			handle(line, out)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

func handle(raw string, out chan<- event.Event) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	var l streamLine
	if err := json.Unmarshal([]byte(trimmed), &l); err != nil {
		out <- event.Text{S: strings.TrimRight(raw, "\r\n") + "\n"}
		return
	}
	switch l.Type {
	case "system":
		if l.Subtype == "init" && l.SessionID != "" {
			out <- event.Session{ID: l.SessionID}
		}
	case "stream_event":
		if l.Event.Type == "content_block_delta" && l.Event.Delta.Type == "text_delta" {
			out <- event.Text{S: l.Event.Delta.Text}
		}
	case "assistant":
		for _, c := range l.Message.Content {
			if c.Type == "tool_use" {
				out <- event.Tool{Name: c.Name, Summary: summary(c.Input)}
			}
		}
	case "result":
		if l.IsError {
			msg := strings.Join(l.Errors, "; ")
			if msg == "" {
				msg = l.Result
			}
			if msg == "" {
				msg = "error"
			}
			out <- event.Error{Msg: msg}
		}
		if d := denied(l); len(d) > 0 {
			out <- event.Denied{Tools: d}
		}
		if !l.IsError {
			out <- event.Done{}
		}
	}
}

func denied(l streamLine) []string {
	seen := map[string]bool{}
	var names []string
	for _, d := range l.PermissionDenials {
		if !seen[d.ToolName] {
			seen[d.ToolName] = true
			names = append(names, d.ToolName)
		}
	}
	sort.Strings(names)
	return names
}

func summary(in map[string]json.RawMessage) string {
	for _, k := range []string{"command", "file_path", "pattern", "url", "description"} {
		raw, ok := in[k]
		if !ok {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) != nil {
			s = string(raw)
		}
		if s == "" {
			continue
		}
		if r := []rune(s); len(r) > 120 {
			s = string(r[:120])
		}
		return s
	}
	return ""
}
