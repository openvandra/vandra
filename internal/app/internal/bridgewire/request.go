// Package bridgewire maps modelwire's neutral conversation to the bridge protocol.
package bridgewire

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/Bowl42/modelwire/dialect/openai/responses"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const MaxItems = 20000
const MaxTools = 1000
const CustomSchema = `{"type":"object","properties":{"input":{"type":"string"}},"required":["input"]}`

func Object(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "{}", nil
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' || !json.Valid(raw) {
		return "", errors.New("expected a JSON object")
	}
	var b bytes.Buffer
	_ = json.Compact(&b, raw)
	return b.String(), nil
}

func Image(p neutral.Part) (*apppb.BridgeImage, error) {
	m := p.Media
	if m == nil || m.URL != "" || m.FileID != "" {
		return nil, errors.New("images must carry inline base64 data")
	}
	switch m.MIMEType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return nil, errors.New("unsupported image media type")
	}
	return &apppb.BridgeImage{MediaType: m.MIMEType, Data: m.Data}, nil
}

func Turn(r *neutral.Request, origin string) (*apppb.BridgeTurn, error) {
	if r.Model == "" || len(r.Messages) == 0 {
		return nil, errors.New("model and messages are required")
	}
	if len(r.Tools) > MaxTools {
		return nil, errors.New("too many tools")
	}
	t := &apppb.BridgeTurn{Model: r.Model}
	var system []string
	for _, p := range r.System {
		if p.Type == neutral.PartText {
			system = append(system, p.Text)
		}
	}
	t.System = strings.Join(system, "\n\n")
	if r.MaxOutputTokens != nil {
		if *r.MaxOutputTokens < 0 {
			return nil, errors.New("output limit must be non-negative")
		}
		t.MaxTokens = int32(min(*r.MaxOutputTokens, math.MaxInt32))
	}
	if th := r.Thinking; th != nil {
		switch th.Level {
		case "none", "minimal":
			t.Effort = "low"
		case "low", "medium", "high", "xhigh", "max":
			t.Effort = th.Level
		case "ultra", "persistent":
			t.Effort = "max"
		}
		if th.Level == "" && th.Mode == "enabled" && th.Budget != nil {
			switch {
			case *th.Budget < 4096:
				t.Effort = "low"
			case *th.Budget < 16384:
				t.Effort = "medium"
			default:
				t.Effort = "high"
			}
		}
	}
	calls := map[string]bool{}
	for _, m := range r.Messages {
		for _, p := range m.Parts {
			var it *apppb.BridgeItem
			switch p.Type {
			case neutral.PartText, neutral.PartRefusal:
				if p.Text == "" {
					continue
				}
				it = &apppb.BridgeItem{Kind: &apppb.BridgeItem_User{User: p.Text}}
				if m.Role == neutral.RoleAssistant {
					it.Kind = &apppb.BridgeItem_Assistant{Assistant: p.Text}
				}
			case neutral.PartImage:
				img, err := Image(p)
				if err != nil {
					return nil, err
				}
				it = &apppb.BridgeItem{Kind: &apppb.BridgeItem_Image{Image: img}}
			case neutral.PartReasoning:
				if origin != "openai.responses" && p.Reasoning.Encrypted != "" {
					continue
				}
				sig := p.Signature
				if p.Reasoning.Encrypted != "" {
					sig = p.Reasoning.Encrypted
				}
				it = &apppb.BridgeItem{Kind: &apppb.BridgeItem_Thinking{Thinking: &apppb.BridgeThinking{Text: p.Reasoning.Text, Signature: sig}}}
			case neutral.PartToolCall:
				c := p.ToolCall
				if p.Extra.Of(responses.Name)["arguments"] != nil {
					return nil, errors.New("invalid tool arguments")
				}
				args, err := Object(c.Arguments)
				if c.Freeform {
					b, _ := json.Marshal(struct {
						Input string `json:"input"`
					}{c.Input})
					args = string(b)
					err = nil
				}
				if err != nil {
					return nil, err
				}
				it = &apppb.BridgeItem{Kind: &apppb.BridgeItem_Call{Call: &apppb.BridgeToolCall{Id: c.ID, Name: c.Name, Arguments: args}}}
				calls[c.ID] = true
			case neutral.PartToolResult:
				c := p.ToolResult
				if origin == responses.Name && !calls[c.CallID] {
					continue
				}
				res := &apppb.BridgeToolResult{CallId: c.CallID, Error: c.IsError}
				var texts []string
				for _, part := range c.Content {
					switch part.Type {
					case neutral.PartText:
						texts = append(texts, part.Text)
					case neutral.PartImage:
						img, err := Image(part)
						if err != nil {
							return nil, err
						}
						res.Images = append(res.Images, img)
					}
				}
				res.Text = strings.Join(texts, "\n")
				it = &apppb.BridgeItem{Kind: &apppb.BridgeItem_Result{Result: res}}
			}
			if it != nil {
				if len(t.Items) == MaxItems {
					return nil, errors.New("too many conversation items")
				}
				t.Items = append(t.Items, it)
			}
		}
	}
	for _, tool := range r.Tools {
		if tool.Builtin != "" || tool.Raw != nil {
			continue
		}
		if len(t.Tools) == MaxTools {
			return nil, errors.New("too many tools")
		}
		if tool.Name == "" {
			return nil, errors.New("tool name is required")
		}
		schema, err := Object(tool.Parameters)
		if err != nil {
			return nil, err
		}
		if schema == "{}" {
			schema = `{"type":"object","properties":{}}`
		}
		if tool.Freeform {
			schema = CustomSchema
		}
		desc := tool.Description
		if tool.Freeform {
			var f struct{ Type, Syntax, Definition string }
			_ = json.Unmarshal(tool.Grammar[responses.Name], &f)
			if f.Type == "grammar" && f.Definition != "" {
				desc += "\n\nInput format (" + f.Syntax + " grammar):\n" + f.Definition
			}
		}
		t.Tools = append(t.Tools, &apppb.BridgeTool{Name: tool.Name, Description: desc, Schema: schema})
	}
	return t, nil
}
