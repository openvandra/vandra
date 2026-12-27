package fakemodel

import (
	"encoding/json"
	"fmt"
	"github.com/Bowl42/modelwire/dialect/anthropic"
	"net/http"
	"testing"
	"time"
)

// AnthropicReply scripts a message or an HTTP error.
type AnthropicReply struct {
	Blocks     []Block
	StopReason string
	Status     int
	Message    string
	// InputTokens overrides the synthetic usage reported for this request.
	InputTokens int64
	// Pieces is how many deltas each block streams in, Pace how long
	// before each: a slow answer.
	Pieces int
	Pace   time.Duration
	// Cut ends a streamed answer after its blocks, before the message
	// ends: a connection lost mid-answer.
	Cut bool
}

// Anthropic serves the Messages API.
type Anthropic struct {
	server[AnthropicRequest]
	script func(AnthropicRequest) AnthropicReply
}

// NewAnthropic starts a server closed by t.Cleanup.
func NewAnthropic(t testing.TB, script func(AnthropicRequest) AnthropicReply) *Anthropic {
	t.Helper()
	a := &Anthropic{script: script}
	a.clone = AnthropicRequest.clone
	a.start(t, a.serve)
	return a
}

func anthropicError(w http.ResponseWriter, status int, message string) {
	modelError(anthropic.Messages, w, status, message)
}

func (a *Anthropic) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/" && (r.Method == "HEAD" || r.Method == "GET"):
		w.WriteHeader(http.StatusOK)
	case r.URL.Path == "/v1/models" && r.Method == "GET":
		writeJSON(w, http.StatusOK, map[string]any{
			"data":     []any{map[string]any{"type": "model", "id": "claude-fake", "display_name": "Claude Fake", "created_at": "2025-01-01T00:00:00Z"}},
			"has_more": false, "first_id": "claude-fake", "last_id": "claude-fake",
		})
	case r.Method == "POST" && (r.URL.Path == "/v1/messages" || r.URL.Path == "/v1/messages/count_tokens"):
		body, ok := readBody(w, r, anthropicError)
		if !ok {
			return
		}
		if r.URL.Path == "/v1/messages/count_tokens" {
			writeJSON(w, http.StatusOK, map[string]any{"input_tokens": max(1, len(body)/4)})
			return
		}
		a.message(w, r, body)
	default:
		a.unknown(w, r, anthropicError)
	}
}

func (a *Anthropic) message(w http.ResponseWriter, r *http.Request, body []byte) {
	var wire struct {
		Model    string
		System   json.RawMessage
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
		Tools  []struct{ Name string }
		Stream bool
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		anthropicError(w, http.StatusBadRequest, err.Error())
		return
	}
	req := AnthropicRequest{Model: wire.Model, Stream: wire.Stream, Header: r.Header.Clone(), Body: body}
	if len(wire.System) > 0 {
		blocks, err := contentBlocks(wire.System)
		if err != nil {
			anthropicError(w, http.StatusBadRequest, err.Error())
			return
		}
		req.System = blockText(blocks)
	}
	for _, msg := range wire.Messages {
		blocks, err := contentBlocks(msg.Content)
		if err != nil {
			anthropicError(w, http.StatusBadRequest, err.Error())
			return
		}
		req.Messages = append(req.Messages, AnthropicMessage{Role: msg.Role, Content: blocks})
	}
	for _, tool := range wire.Tools {
		req.Tools = append(req.Tools, tool.Name)
	}
	a.record(req)
	reply := a.script(req)
	if reply.Status != 0 {
		anthropicError(w, reply.Status, reply.Message)
		return
	}
	stop := reply.StopReason
	if stop == "" {
		stop = "end_turn"
		for _, b := range reply.Blocks {
			if b.Type == "tool_use" {
				stop = "tool_use"
			}
		}
	}
	content := make([]any, 0, len(reply.Blocks))
	for _, b := range reply.Blocks {
		content = append(content, blockWire(b))
	}
	message := map[string]any{
		"id": fmt.Sprintf("msg_%d", a.sequence.Add(1)), "type": "message", "role": "assistant", "model": wire.Model,
		"content": content, "stop_reason": stop, "stop_sequence": nil, "usage": map[string]any{"input_tokens": max(1, reply.InputTokens), "output_tokens": 1},
	}
	resp, err := decodeReply(anthropic.Messages, marshal(message))
	if err != nil {
		anthropicError(w, 500, err.Error())
		return
	}
	encodeReply(anthropic.Messages, w, req.Stream, resp, pacing{reply.Pieces, reply.Pace, reply.Cut})
}

func blockWire(b Block) map[string]any {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(marshal(b), &fields)
	wire := make(map[string]any, len(fields))
	for key, value := range fields {
		wire[key] = value
	}
	switch b.Type {
	case "text":
		wire["text"] = b.Text
	case "thinking":
		wire["thinking"], wire["signature"] = b.Thinking, "sig"
	}
	return wire
}
