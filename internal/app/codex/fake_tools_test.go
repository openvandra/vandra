package codex

import "encoding/json"

func (s *server) playTool(turn, prompt string) {
	id := "tool-" + turn
	item := map[string]any{
		"type": "dynamicToolCall", "id": id, "namespace": "vandra", "tool": "echo",
		"arguments": map[string]any{"text": "hi"}, "status": "inProgress", "contentItems": nil, "success": nil,
	}
	s.item("item/started", turn, item)
	params := map[string]any{"turnId": turn, "callId": id, "namespace": "vandra", "tool": "echo", "arguments": item["arguments"]}
	if prompt == "tool-other" {
		params["namespace"] = nil
	}
	if prompt == "tool-bad" {
		params["namespace"] = 1
	}
	first := s.request("100", "item/tool/call", params)
	if prompt == "tool-hang" {
		<-s.inter
		item["status"], item["success"] = "failed", false
		s.item("item/completed", turn, item)
		s.done(turn, "interrupted", "")
		return
	}
	var second <-chan message
	if prompt == "tool-twice" {
		second = s.request("101", "item/tool/call", params)
		// The test releases the call after this reaches the turn, past both requests.
		s.item("item/started", turn, item)
	}
	var answer message
	select {
	case answer = <-first:
	case <-s.conn().done:
		return
	}
	if second != nil {
		select {
		case other := <-second:
			if string(other.Result) != string(answer.Result) || other.Error != nil {
				s.t.Errorf("tool replies differ: %s and %s", answer.Result, other.Result)
			}
		case <-s.conn().done:
			return
		}
	}
	var result struct {
		Content []toolContent `json:"contentItems"`
		Success bool          `json:"success"`
	}
	if err := json.Unmarshal(answer.Result, &result); err != nil || answer.Error != nil {
		s.t.Errorf("tool reply: %s, error %v, decode %v", answer.Result, answer.Error, err)
	}
	item["contentItems"], item["success"], item["status"] = result.Content, result.Success, "completed"
	if !result.Success {
		item["status"] = "failed"
	}
	s.item("item/completed", turn, item)
	s.done(turn, "completed", "")
}
