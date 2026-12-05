// Package claude adapts the Claude Code CLI.
//
// Importing this package (usually with a blank import) registers it in the
// backend registry.
package claude

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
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

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ValidSessionID: Claude Code session ids are UUIDs.
func (*Claude) ValidSessionID(id string) bool { return uuidRE.MatchString(id) }

// Command returns the invocation. The prompt goes on stdin, not argv: argv is
// visible in ps and the prompt can carry terminal context. A leading "-" in
// the prompt is therefore never taken as a flag.
func (c *Claude) Command(req backend.Request) (backend.Invocation, error) {
	argv, err := c.argv(req, false)
	if err != nil {
		return backend.Invocation{}, err
	}
	return backend.Invocation{Argv: argv, Stdin: req.Prompt}, nil
}

// argv validates req and builds the command line; warm adds
// --input-format stream-json.
func (c *Claude) argv(req backend.Request, warm bool) ([]string, error) {
	known := false
	for _, m := range c.Modes() {
		if m.Name == req.Mode {
			known = true
		}
	}
	if !known {
		return nil, fmt.Errorf("claude: unknown mode %q", req.Mode)
	}
	if req.SessionID == "" {
		if req.Resume {
			return nil, errors.New("claude: resume needs a session id")
		}
		return nil, errors.New("claude: new session needs a preset session id")
	}
	sessionFlag := "--session-id"
	if req.Resume {
		sessionFlag = "--resume"
	}
	argv := []string{"claude", "-p"}
	if warm {
		argv = append(argv, "--input-format", "stream-json")
	}
	argv = append(argv, "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--permission-mode="+req.Mode, "--permission-prompts", "none",
		sessionFlag, req.SessionID)
	if req.Model != "" {
		argv = append(argv, "--model="+req.Model) // one argv element: a value starting with "-" is never a flag
	}
	if req.NoMCP {
		argv = append(argv, "--strict-mcp-config")
	}
	if req.Settings != "" {
		// only our hook; the user's own settings still load as usual
		if !filepath.IsAbs(req.Settings) {
			return nil, fmt.Errorf("claude: settings path %q is not absolute", req.Settings)
		}
		argv = append(argv, "--settings", req.Settings)
	}
	return argv, nil
}

// LoginHint is the command that signs in.
func (*Claude) LoginHint() string { return "claude auth login" }

// InstallHint is how to install Claude Code.
func (*Claude) InstallHint() string {
	return "curl -fsSL https://claude.ai/install.sh | bash   (or: npm i -g @anthropic-ai/claude-code)"
}

// envelope is decoded first; only a JSON syntax error here counts as a
// malformed line. Sub-parts stay raw and are decoded tolerantly per type.
type envelope struct {
	Type              string          `json:"type"`
	Subtype           string          `json:"subtype"`
	SessionID         string          `json:"session_id"`
	IsError           bool            `json:"is_error"`
	Message           json.RawMessage `json:"message"`
	Event             json.RawMessage `json:"event"`
	Result            json.RawMessage `json:"result"`
	Errors            json.RawMessage `json:"errors"`
	PermissionDenials json.RawMessage `json:"permission_denials"`
	Usage             json.RawMessage `json:"usage"`
	ModelUsage        json.RawMessage `json:"model_usage_since_last_result"`
}

// cacheUsage extracts the turn's prompt-cache token counts from a result
// line: the classic top-level usage object (snake_case) if present, else the
// sum of the per-model model_usage_since_last_result entries (camelCase) that
// current Claude Code versions emit. ok is false when neither is present.
func cacheUsage(l envelope) (u event.Usage, ok bool) {
	var snake struct {
		Creation *int `json:"cache_creation_input_tokens"`
		Read     *int `json:"cache_read_input_tokens"`
	}
	if json.Unmarshal(l.Usage, &snake) == nil && (snake.Creation != nil || snake.Read != nil) {
		if snake.Creation != nil {
			u.CacheWrite = *snake.Creation
		}
		if snake.Read != nil {
			u.CacheRead = *snake.Read
		}
		return u, true
	}
	var models map[string]struct {
		Read     *int `json:"cacheReadInputTokens"`
		Creation *int `json:"cacheCreationInputTokens"`
	}
	if json.Unmarshal(l.ModelUsage, &models) != nil {
		return u, false
	}
	for _, m := range models {
		if m.Creation == nil && m.Read == nil {
			continue
		}
		ok = true
		if m.Creation != nil {
			u.CacheWrite += *m.Creation
		}
		if m.Read != nil {
			u.CacheRead += *m.Read
		}
	}
	return u, ok
}

// Parse converts Claude's stream-json output into events until EOF. See
// backend.Backend.Parse for the turn contract: a result line yields Denied
// (if any denials, one entry each) and then exactly one of Done or Error.
// system/permission_denied events are ignored. Only lines that are not valid
// JSON are surfaced as raw Text; type mismatches inside valid JSON are
// ignored or coerced.
func (*Claude) Parse(r io.Reader, out chan<- event.Event) error {
	p := &parser{out: out}
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			p.handle(line)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// parser carries the per-stream state: the last Status sent, so repeats are
// dropped.
type parser struct {
	out  chan<- event.Event
	last event.Status
}

// status sends st unless it equals the last one sent.
func (p *parser) status(st event.Status) {
	if st != p.last {
		p.last = st
		p.out <- st
	}
}

// handle maps one output line to events. It reports whether the line was a
// result line, i.e. the turn's terminal event was sent.
func (p *parser) handle(raw string) (terminal bool) {
	out := p.out
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	var l envelope
	if err := json.Unmarshal([]byte(trimmed), &l); err != nil {
		var syn *json.SyntaxError
		if errors.As(err, &syn) || !json.Valid([]byte(trimmed)) {
			out <- event.Text{S: strings.TrimRight(raw, "\r\n") + "\n"}
			return
		}
		// Valid JSON whose envelope fields have the wrong type (or a
		// non-object): not ours to dump.
		return
	}
	switch l.Type {
	case "system":
		if l.Subtype == "init" && l.SessionID != "" {
			out <- event.Session{ID: l.SessionID}
		}
		if l.Subtype == "init" {
			p.status(event.Status{Phase: event.Connecting})
		}
	case "user": // a tool result came back; the model works on it next
		p.status(event.Status{Phase: event.Thinking})
	case "stream_event":
		var ev struct {
			Type         string `json:"type"`
			ContentBlock struct {
				Type string `json:"type"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		}
		if json.Unmarshal(l.Event, &ev) != nil {
			return
		}
		switch {
		case ev.Type == "message_start":
			// The model is working, unless a thinking or tool status already says so.
			if p.last.Phase != event.Thinking && p.last.Phase != event.Running {
				p.status(event.Status{Phase: event.Thinking})
			}
		case ev.Type == "content_block_start":
			switch ev.ContentBlock.Type {
			case "thinking":
				p.status(event.Status{Phase: event.Thinking})
			case "tool_use":
				p.status(event.Status{Phase: event.Running, Detail: ev.ContentBlock.Name})
			case "text":
				p.status(event.Status{Phase: event.Answering})
			}
		case ev.Type == "content_block_delta" && ev.Delta.Type == "text_delta":
			p.status(event.Status{Phase: event.Answering})
			out <- event.Text{S: ev.Delta.Text}
		}
	case "assistant":
		var m struct {
			Content []json.RawMessage `json:"content"`
		}
		if json.Unmarshal(l.Message, &m) != nil {
			return
		}
		for _, rawBlock := range m.Content {
			var c struct {
				Type  string          `json:"type"`
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			}
			if json.Unmarshal(rawBlock, &c) != nil || c.Type != "tool_use" {
				continue
			}
			out <- event.Tool{Name: c.Name, Summary: summary(c.Input)}
		}
	case "result":
		if d := denied(l.PermissionDenials); len(d) > 0 {
			out <- event.Denied{Tools: d}
		}
		if u, ok := cacheUsage(l); ok {
			out <- u
		}
		if !l.IsError {
			out <- event.Done{}
			return true
		}
		msg := errorMessage(l)
		kind := classify(msg)
		if interrupted(l, msg) {
			kind = event.ErrInterrupted
		}
		out <- event.Error{Msg: msg, Kind: kind}
		return true
	}
	return false
}

// interrupted reports whether a result error is the outcome of an interrupt
// control request: the CLI tags it with an "[ede_diagnostic]" error, or
// subtype error_during_execution with result_type=user.
func interrupted(l envelope, msg string) bool {
	return strings.Contains(msg, "[ede_diagnostic]") ||
		(l.Subtype == "error_during_execution" && strings.Contains(msg, "result_type=user"))
}

func errorMessage(l envelope) string {
	var errs []string
	if json.Unmarshal(l.Errors, &errs) == nil {
		if msg := strings.Join(errs, "; "); msg != "" {
			return msg
		}
	} else {
		// Mixed or non-string entries: keep the strings.
		var any []json.RawMessage
		if json.Unmarshal(l.Errors, &any) == nil {
			var parts []string
			for _, e := range any {
				var s string
				if json.Unmarshal(e, &s) == nil && s != "" {
					parts = append(parts, s)
				}
			}
			if msg := strings.Join(parts, "; "); msg != "" {
				return msg
			}
		}
	}
	var res string
	if json.Unmarshal(l.Result, &res) == nil && res != "" {
		return res
	}
	return "error"
}

// authPhrases are lowercase fragments suggesting missing or bad credentials.
// This is a heuristic on free text and may miss or over-match.
var authPhrases = []string{"not logged in", "please run /login", "invalid api key", "authentication"}

// classify maps a message to a backend-neutral kind (heuristic).
func classify(msg string) event.ErrKind {
	if strings.Contains(msg, "No conversation found with session ID") {
		return event.ErrUnknownSession
	}
	low := strings.ToLower(msg)
	for _, p := range authPhrases {
		if strings.Contains(low, p) {
			return event.ErrNotLoggedIn
		}
	}
	return event.ErrOther
}

// denied returns one entry per permission denial, in order, without de-dup.
func denied(raw json.RawMessage) []string {
	var ds []json.RawMessage
	if json.Unmarshal(raw, &ds) != nil {
		return nil
	}
	var names []string
	for _, d := range ds {
		var v struct {
			ToolName string `json:"tool_name"`
		}
		if json.Unmarshal(d, &v) == nil {
			names = append(names, v.ToolName)
		}
	}
	return names
}

func summary(raw json.RawMessage) string {
	var in map[string]json.RawMessage
	if json.Unmarshal(raw, &in) != nil {
		return ""
	}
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
