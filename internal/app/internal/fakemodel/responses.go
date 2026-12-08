package fakemodel

import (
	"encoding/json"
	"fmt"
	"github.com/Bowl42/modelwire/dialect/openai/responses"
	"net/http"
	"strings"
	"testing"
)

// ResponsesReply scripts output items or an HTTP error.
type ResponsesReply struct {
	Items   []json.RawMessage
	Status  int
	Message string
}

// Responses serves the Responses API.
type Responses struct {
	server[ResponsesRequest]
	script func(ResponsesRequest) ResponsesReply
}

// NewResponses starts a server closed by t.Cleanup.
func NewResponses(t testing.TB, script func(ResponsesRequest) ResponsesReply) *Responses {
	t.Helper()
	s := &Responses{script: script}
	s.clone = ResponsesRequest.clone
	s.start(t, s.serve)
	return s
}

// OutputText returns an assistant message item.
func OutputText(s string) json.RawMessage {
	return marshal(map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": s}}})
}

// FunctionCall returns a function call with JSON arguments.
func FunctionCall(callID, name string, args any) json.RawMessage {
	call := map[string]any{"type": "function_call", "call_id": callID, "name": name, "arguments": string(marshal(args))}
	if namespace, tool, ok := strings.Cut(name, "::"); ok {
		call["namespace"], call["name"] = namespace, tool
	}
	return marshal(call)
}

// Reasoning returns a reasoning summary item.
func Reasoning(summary string) json.RawMessage {
	return marshal(map[string]any{"type": "reasoning", "summary": []any{map[string]any{"type": "summary_text", "text": summary}}, "content": []any{}})
}

func responsesError(w http.ResponseWriter, status int, message string) {
	modelError(responses.Responses, w, status, message)
}

func (s *Responses) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/v1/models" && r.Method == "GET":
		writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": []any{map[string]any{"id": "fake-model", "object": "model"}}})
	case r.URL.Path == "/v1/responses" && r.Method == "POST":
		s.respond(w, r)
	default:
		s.unknown(w, r, responsesError)
	}
}

func (s *Responses) respond(w http.ResponseWriter, r *http.Request) {
	body, ok := readBody(w, r, responsesError)
	if !ok {
		return
	}
	var wire struct {
		Model        string
		Instructions string
		Input        []json.RawMessage
		Tools        []json.RawMessage
		Stream       bool
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		responsesError(w, http.StatusBadRequest, err.Error())
		return
	}
	req := ResponsesRequest{Model: wire.Model, Instructions: wire.Instructions, Input: wire.Input, Stream: wire.Stream, Header: r.Header.Clone(), Body: body}
	var collect func([]json.RawMessage, string)
	collect = func(tools []json.RawMessage, namespace string) {
		for _, raw := range tools {
			var tool struct {
				Type, Name string
				Tools      []json.RawMessage
			}
			_ = json.Unmarshal(raw, &tool)
			if tool.Type == "namespace" {
				collect(tool.Tools, tool.Name)
			} else if namespace != "" {
				req.Tools = append(req.Tools, namespace+"::"+tool.Name)
			} else {
				req.Tools = append(req.Tools, tool.Name)
			}
		}
	}
	collect(wire.Tools, "")
	if len(req.Tools) == 0 {
		req.Tools = req.codeTools()
	}
	s.record(req)
	reply := s.script(req)
	if reply.Status != 0 {
		responsesError(w, reply.Status, reply.Message)
		return
	}
	items := make([]map[string]any, len(reply.Items))
	for i, raw := range reply.Items {
		if err := json.Unmarshal(raw, &items[i]); err != nil || items[i] == nil {
			responsesError(w, http.StatusInternalServerError, "invalid scripted output item")
			return
		}
		if items[i]["id"] == nil || items[i]["id"] == "" {
			prefix := "msg_"
			switch items[i]["type"] {
			case "function_call":
				prefix = "fc_"
			case "reasoning":
				prefix = "rs_"
			}
			items[i]["id"] = fmt.Sprintf("%s%d", prefix, s.sequence.Add(1))
		}
	}
	id := fmt.Sprintf("resp_%d", s.sequence.Add(1))
	body = marshal(map[string]any{"id": id, "object": "response", "status": "completed", "model": wire.Model, "output": items, "usage": map[string]any{
		"input_tokens": 1000, "input_tokens_details": map[string]any{"cached_tokens": 600}, "output_tokens": 50, "output_tokens_details": map[string]any{"reasoning_tokens": 20}, "total_tokens": 1050,
	}})
	resp, err := decodeReply(responses.Responses, body)
	if err != nil {
		responsesError(w, 500, err.Error())
		return
	}
	encodeReply(responses.Responses, w, req.Stream, resp, pacing{})
}
