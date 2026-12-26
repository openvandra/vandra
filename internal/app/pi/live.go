package pi

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// liveEvery bounds how often a block still being written is shown again.
const liveEvery = 100 * time.Millisecond

// streaming is the assistant message pi is writing, shown as live items
// under the ids its session file will give them.
type streaming struct {
	at     int64
	blocks map[int]*liveBlock
}

type liveBlock struct {
	block
	// written is a text or thinking block's text so far.
	written strings.Builder
	shown   time.Time
}

// event takes one of pi's events about messages and tools.
func (s *streaming) event(r record, out app.Output) {
	var e struct {
		Type    string  `json:"type"`
		Message message `json:"message"`
		Event   struct {
			Type         string          `json:"type"`
			ContentIndex int             `json:"contentIndex"`
			Delta        string          `json:"delta"`
			Content      string          `json:"content"`
			ID           string          `json:"id"`
			ToolName     string          `json:"toolName"`
			ToolCall     json.RawMessage `json:"toolCall"`
		} `json:"assistantMessageEvent"`
	}
	if json.Unmarshal(r.raw, &e) != nil {
		return
	}
	switch e.Type {
	case "message_start":
		if e.Message.Role == "assistant" {
			s.at, s.blocks = e.Message.Timestamp, map[int]*liveBlock{}
		}
		return
	case "message_end":
		s.blocks = nil
		return
	case "tool_execution_start":
		return
	}
	if s.blocks == nil {
		return
	}
	ev := e.Event
	b := s.blocks[ev.ContentIndex]
	if b == nil {
		if len(s.blocks) >= maxBlocks {
			return
		}
		b = &liveBlock{}
		s.blocks[ev.ContentIndex] = b
	}
	final := false
	switch ev.Type {
	case "text_start":
		b.Type = "text"
	case "thinking_start":
		b.Type = "thinking"
	case "text_delta", "thinking_delta":
		b.Type = strings.TrimSuffix(ev.Type, "_delta")
		if b.written.Len() < maxText {
			b.written.WriteString(ev.Delta)
		}
	case "text_end":
		b.Type, b.Text, final = "text", ev.Content, true
	case "thinking_end":
		b.Type, b.Thinking, final = "thinking", ev.Content, true
	case "toolcall_start":
		b.Type, b.ID, b.Name, final = "toolCall", ev.ID, ev.ToolName, true
	case "toolcall_delta":
		// Its arguments show once whole.
		return
	case "toolcall_end":
		var c block
		if json.Unmarshal(ev.ToolCall, &c) == nil {
			b.block, final = c, true
			b.Type = "toolCall"
		}
	default:
		return
	}
	if !final && time.Since(b.shown) < liveEvery {
		return
	}
	if !final {
		b.Text, b.Thinking = "", ""
		if b.Type == "text" {
			b.Text = b.written.String()
		} else {
			b.Thinking = b.written.String()
		}
	}
	if it := blockItem(blockID(s.at, ev.ContentIndex), b.block); it != nil {
		b.shown = time.Now()
		_ = out.Live(app.Live{Item: it})
	}
}

// maxBlocks bounds the blocks of a message followed live.
const maxBlocks = 256
