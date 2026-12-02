package claude

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/vitahoang/cli-agent/internal/backend"
	"github.com/vitahoang/cli-agent/internal/event"
)

var _ backend.Warmer = (*Claude)(nil)

// WarmCommand returns the long-lived process: Command's argv plus
// --input-format stream-json, with nothing on stdin (turns are sent as
// EncodeTurn lines). Session and mode rules are the same as Command's.
func (c *Claude) WarmCommand(req backend.Request) (backend.Invocation, error) {
	argv, err := c.argv(req, true)
	if err != nil {
		return backend.Invocation{}, err
	}
	return backend.Invocation{Argv: argv}, nil
}

func line(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil { // only plain strings and structs are marshalled
		panic(err)
	}
	return append(b, '\n')
}

// EncodeTurn returns the stdin line for one user turn.
func (*Claude) EncodeTurn(prompt string) []byte {
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	return line(struct {
		Type    string `json:"type"`
		Message msg    `json:"message"`
	}{"user", msg{"user", prompt}})
}

type controlRequest struct {
	Type      string         `json:"type"`
	RequestID string         `json:"request_id"`
	Request   map[string]any `json:"request"`
}

// EncodeSetMode returns the control request that switches the permission mode.
func (c *Claude) EncodeSetMode(mode string, requestID string) ([]byte, error) {
	for _, m := range c.Modes() {
		if m.Name == mode {
			return line(controlRequest{"control_request", requestID,
				map[string]any{"subtype": "set_permission_mode", "mode": mode}}), nil
		}
	}
	return nil, fmt.Errorf("claude: unknown mode %q", mode)
}

// EncodeInterrupt returns the control request that interrupts the running turn.
func (*Claude) EncodeInterrupt(requestID string) []byte {
	return line(controlRequest{"control_request", requestID, map[string]any{"subtype": "interrupt"}})
}

// ParseControlResponse recognises the CLI's answer to a control request:
//
//	{"type":"control_response","response":{"subtype":"success","request_id":"z","response":{"mode":"plan"}}}
//	{"type":"control_response","response":{"subtype":"error","request_id":"x","error":"Cannot set …","error_code":"bypass_not_launched"}}
//
// (testdata/warm_setmode_error.jsonl, Claude Code 2.1.334). Only subtype
// "success" is ok; an error's message is "<error> (<error_code>)". Any
// other line has isControl false.
func (*Claude) ParseControlResponse(l []byte) (requestID string, ok bool, errMsg string, isControl bool) {
	var v struct {
		Type     string `json:"type"`
		Response *struct {
			Subtype   string `json:"subtype"`
			RequestID string `json:"request_id"`
			Error     string `json:"error"`
			ErrorCode string `json:"error_code"`
		} `json:"response"`
	}
	if json.Unmarshal(l, &v) != nil || v.Type != "control_response" || v.Response == nil {
		return "", false, "", false
	}
	r := v.Response
	if r.Subtype == "success" {
		return r.RequestID, true, "", true
	}
	msg := r.Error
	if r.ErrorCode != "" {
		if msg != "" {
			msg += " "
		}
		msg += "(" + r.ErrorCode + ")"
	}
	if msg == "" {
		msg = "control request failed (subtype " + strconv.Quote(r.Subtype) + ")"
	}
	return r.RequestID, false, msg, true
}

// ParseTurn reads one turn from a continuous stream; see backend.Warmer.
// It shares line handling with Parse. Each call starts with fresh Status
// de-duplication state, so every turn reports its own phases. At EOF with
// no result it returns io.EOF unwrapped.
func (*Claude) ParseTurn(r *bufio.Reader, out chan<- event.Event) error {
	p := &parser{out: out}
	for {
		l, err := r.ReadString('\n')
		if len(l) > 0 && p.handle(l) {
			return nil
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return io.EOF
			}
			return err
		}
	}
}
