package claude

import (
	"bytes"
	"encoding/json"
)

// nativeTail keeps every native byte. Only complete, content-matched blocks
// count as covered; unknown messages or a partial block require reconstruction.
func nativeTail(native []byte, t transcriptOf) ([]byte, bool) {
	expected, ok := nativeMessages(transcript(t))
	if !ok || len(expected) == 0 {
		return nil, false
	}
	actual, ok := nativeMessages(native)
	if !ok || len(actual) == 0 {
		return nil, false
	}
	ei, bi := 0, 0
	var lastID string
	for _, entry := range actual {
		for _, block := range entry.blocks {
			if ei == len(expected) || entry.role != expected[ei].role || !sameNativeBlock(block, expected[ei].blocks[bi]) {
				return nil, false
			}
			lastID = entry.messageID
			bi++
			if bi == len(expected[ei].blocks) {
				ei++
				bi = 0
			}
		}
	}
	// Attach to the last native chain entry, including its environment reminders.
	var parent string
	for line := range bytes.Lines(native) {
		var e struct {
			UUID string `json:"uuid"`
			Side bool   `json:"isSidechain"`
		}
		if json.Unmarshal(line, &e) != nil || e.Side {
			return nil, false
		}
		if e.UUID != "" {
			parent = e.UUID
		}
	}
	if parent == "" {
		return nil, false
	}
	out := append([]byte(nil), native...)
	for i := ei; i < len(expected); i++ {
		e := expected[i]
		if i == ei && bi != 0 {
			e.blocks = e.blocks[bi:]
			if e.role == "assistant" {
				e.message["id"] = lastID
			}
		}
		e.message["content"] = e.blocks
		oldID, _ := e.fields["uuid"].(string)
		e.fields["uuid"] = derived("native tail", t.session, parent, oldID)
		e.fields["message"], e.fields["parentUuid"] = e.message, parent
		line, err := json.Marshal(e.fields)
		if err != nil {
			return nil, false
		}
		out = append(append(out, line...), '\n')
		parent, _ = e.fields["uuid"].(string)
	}
	return out, len(out) <= maxNative
}

type nativeMessage struct {
	fields, message map[string]any
	blocks          []any
	role, messageID string
}

func nativeMessages(data []byte) ([]nativeMessage, bool) {
	var messages []nativeMessage
	for line := range bytes.Lines(data) {
		var e map[string]any
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.UseNumber()
		if decoder.Decode(&e) != nil {
			return nil, false
		}
		kind, _ := e["type"].(string)
		if kind != "user" && kind != "assistant" {
			if e["message"] != nil && kind != "api-request-blob" {
				return nil, false
			}
			continue
		}
		if e["isSidechain"] == true || e["isMeta"] == true {
			return nil, false
		}
		message, ok := e["message"].(map[string]any)
		if !ok || message["role"] != kind {
			return nil, false
		}
		content := message["content"]
		if text, ok := content.(string); ok {
			content = []any{map[string]any{"type": "text", "text": text}}
		}
		blocks, ok := content.([]any)
		if !ok || len(blocks) == 0 {
			return nil, false
		}
		id, _ := message["id"].(string)
		messages = append(messages, nativeMessage{fields: e, message: message, blocks: blocks, role: kind, messageID: id})
	}
	return messages, true
}

func sameNativeBlock(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}
