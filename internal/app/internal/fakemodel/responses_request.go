package fakemodel

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// ResponsesRequest is a Responses API request.
type ResponsesRequest struct {
	Model        string
	Instructions string
	Input        []json.RawMessage
	Tools        []string
	Stream       bool
	Header       http.Header
	Body         json.RawMessage
}

type inputItem struct {
	Type    string
	Role    string
	Output  json.RawMessage
	Content []struct{ Type, Text string }
}

// Pi sends user messages without the optional message type.
func (item inputItem) userMessage() bool {
	return item.Role == "user" && (item.Type == "" || item.Type == "message")
}

// FunctionOutputs returns tool outputs after the last user message.
func (r ResponsesRequest) FunctionOutputs() []string {
	var outputs []string
	for _, raw := range r.Input {
		var item inputItem
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		if item.userMessage() {
			outputs = nil
		}
		if !strings.HasSuffix(item.Type, "_output") {
			continue
		}
		var text string
		if json.Unmarshal(item.Output, &text) != nil {
			var parts []struct{ Text string }
			if json.Unmarshal(item.Output, &parts) != nil {
				continue
			}
			texts := make([]string, len(parts))
			for i, part := range parts {
				texts[i] = part.Text
			}
			text = strings.Join(texts, "\n")
		}
		outputs = append(outputs, text)
	}
	return outputs
}

// LastUserText joins input_text parts in the last user message.
func (r ResponsesRequest) LastUserText() string {
	for i := len(r.Input) - 1; i >= 0; i-- {
		var item inputItem
		if json.Unmarshal(r.Input[i], &item) != nil || !item.userMessage() {
			continue
		}
		var texts []string
		for _, part := range item.Content {
			if part.Type == "input_text" {
				texts = append(texts, part.Text)
			}
		}
		return strings.Join(texts, "\n")
	}
	return ""
}

func (r ResponsesRequest) clone() ResponsesRequest {
	r.Header, r.Body, r.Tools = r.Header.Clone(), slices.Clone(r.Body), slices.Clone(r.Tools)
	r.Input = slices.Clone(r.Input)
	for i := range r.Input {
		r.Input[i] = slices.Clone(r.Input[i])
	}
	return r
}

// Code-mode models receive tool declarations in developer instructions
// rather than the Responses tools field.
var codeTool = regexp.MustCompile(`declare const tools: \{ ([a-zA-Z0-9_]+)\(`)

func (r ResponsesRequest) codeTools() []string {
	var tools []string
	for _, raw := range r.Input {
		var item struct{ Type, Role string }
		if json.Unmarshal(raw, &item) != nil || item.Role != "developer" || item.Type != "additional_tools" {
			continue
		}
		for _, match := range codeTool.FindAllStringSubmatch(string(raw), -1) {
			if !slices.Contains(tools, match[1]) {
				tools = append(tools, match[1])
			}
		}
	}
	return tools
}

// ToolCall invokes a declared nested tool through the code runner when present.
func (r ResponsesRequest) ToolCall(callID, name string, args any) json.RawMessage {
	for _, raw := range r.Input {
		var item struct {
			Type, Role string
			Tools      []json.RawMessage
		}
		if json.Unmarshal(raw, &item) != nil || item.Type != "additional_tools" || item.Role != "developer" {
			continue
		}
		var find func([]json.RawMessage, string) json.RawMessage
		find = func(list []json.RawMessage, namespace string) json.RawMessage {
			for _, raw := range list {
				var tool struct {
					Type, Name, Description string
					Tools                   []json.RawMessage
				}
				if json.Unmarshal(raw, &tool) != nil {
					continue
				}
				if tool.Type == "namespace" {
					if call := find(tool.Tools, tool.Name); call != nil {
						return call
					}
				}
				declaration := "declare const tools: { " + name + "("
				if tool.Type == "custom" && strings.Contains(tool.Description, declaration) {
					call := map[string]any{"type": "custom_tool_call", "call_id": callID, "name": tool.Name, "input": "text(await tools." + name + "(" + string(marshal(args)) + "))"}
					if namespace != "" {
						call["namespace"] = namespace
					}
					return marshal(call)
				}
			}
			return nil
		}
		if call := find(item.Tools, ""); call != nil {
			return call
		}
	}
	return FunctionCall(callID, name, args)
}
