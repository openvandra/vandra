package fakemodel

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

// AnthropicRequest is a Messages API request.
type AnthropicRequest struct {
	Model    string
	System   string
	Messages []AnthropicMessage
	Tools    []string
	Stream   bool
	Header   http.Header
	Body     json.RawMessage
}

// AnthropicMessage contains normalized content blocks.
type AnthropicMessage struct {
	Role    string
	Content []Block
}

// Block is an Anthropic content block.
type Block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
}

// Text returns a text block.
func Text(s string) Block { return Block{Type: "text", Text: s} }

// Thinking returns a signed thinking block.
func Thinking(s string) Block { return Block{Type: "thinking", Thinking: s} }

// ToolUse returns a tool call with JSON input.
func ToolUse(id, name string, input any) Block {
	return Block{Type: "tool_use", ID: id, Name: name, Input: marshal(input)}
}

func (r AnthropicRequest) lastUser() []Block {
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if r.Messages[i].Role == "user" {
			return r.Messages[i].Content
		}
	}
	return nil
}

// ToolResults returns tool results in the last user message.
func (r AnthropicRequest) ToolResults() []Block {
	var result []Block
	for _, b := range r.lastUser() {
		if b.Type == "tool_result" {
			result = append(result, b)
		}
	}
	return result
}

// LastUserText joins text blocks in the last user message.
func (r AnthropicRequest) LastUserText() string {
	return blockText(r.lastUser())
}

func blockText(blocks []Block) string {
	var texts []string
	for _, b := range blocks {
		if b.Type == "text" {
			texts = append(texts, b.Text)
		}
	}
	return strings.Join(texts, "\n")
}

func contentBlocks(raw json.RawMessage) ([]Block, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil && strings.TrimSpace(string(raw)) != "null" {
		return []Block{Text(text)}, nil
	}
	var blocks []Block
	err := json.Unmarshal(raw, &blocks)
	return blocks, err
}

func (r AnthropicRequest) clone() AnthropicRequest {
	r.Header, r.Body, r.Tools = r.Header.Clone(), slices.Clone(r.Body), slices.Clone(r.Tools)
	r.Messages = slices.Clone(r.Messages)
	for i := range r.Messages {
		r.Messages[i].Content = slices.Clone(r.Messages[i].Content)
		for j := range r.Messages[i].Content {
			b := &r.Messages[i].Content[j]
			b.Input, b.Content = slices.Clone(b.Input), slices.Clone(b.Content)
		}
	}
	return r
}
