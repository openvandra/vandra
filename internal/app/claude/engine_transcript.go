package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/openvandra/vandra/internal/apppb"
)

// Claude Code takes a conversation's history only by resuming a
// transcript of it. A run that goes on from no run of its conversation
// starts from one written from the request's own history: the engine's own
// file, written anew from the request and retained native retry metadata, of
// the entries Claude Code writes itself for such a conversation, each as
// Claude Code writes it, as it sends the model what its transcript holds:
// the messages, what it adds after a session's first message (opening),
// with no session-specific image notes, as persistence is disabled.

// transcriptTime is when every entry written says it was: the time is not
// the model's to read, and the same history writes the same transcript.
const transcriptTime = "2026-01-01T00:00:00.000Z"

// transcriptOf is what a transcript is written of.
type transcriptOf struct {
	history       []*apppb.BridgeItem
	session, work string
	opening       *opening
	retries       []retryPoint
	// name is the name the engine offers a requester's tool under; model
	// the one its messages say they are of. Only verified reasoning prefixes
	// discarded by native retries are omitted.
	name  func(string) string
	model string
	// day is the date Claude Code says it is, as the opening tells it.
	day string
}

// transcript writes the history Claude Code resumes.
func transcript(t transcriptOf) []byte {
	w := transcriptWriter{transcriptOf: t}
	var said []any
	var user []any
	var results []*resultEntry
	var reminders []string
	var beside []any
	var calls []string
	historyHash := sha256.New()
	var anchor string
	flush := func() {
		switch {
		case len(said) != 0:
			for _, point := range t.retries {
				if point.Anchor != anchor {
					continue
				}
				if kept, ok := retrySaid(said, point); ok {
					said = kept
					for _, message := range point.Messages {
						w.entry("user", map[string]any{"isMeta": true, "turnCompanion": true}, message)
					}
				}
				break
			}
			calls = nil
			for _, block := range said {
				if call, ok := block.(toolUse); ok {
					calls = append(calls, call.ID)
				}
			}
			if len(said) != 0 {
				w.entry("assistant", map[string]any{}, assistantMessage{
					ID: "msg_" + w.id("message")[:8], Type: "message", Role: "assistant", Model: t.model,
					Content: said, Usage: map[string]int{"input_tokens": 0, "output_tokens": 0},
				})
			}
			said = nil
		case len(results) != 0:
			// Live MCP results follow call order, regardless of the order
			// the requester returned them in. Reminder-only blocks beside
			// them fold onto the last call; genuine user steering stays
			// outside tool_result as a queued_command attachment, matching
			// what Claude Code records during live runs.
			order := make(map[string]int, len(calls))
			for i, id := range calls {
				order[id] = i
			}
			slices.SortStableFunc(results, func(a, b *resultEntry) int { return order[a.res.GetCallId()] - order[b.res.GetCallId()] })
			if len(reminders) != 0 {
				results[len(results)-1].extra = reminders
				reminders = nil
			}
			content := make([]any, len(results))
			for i, r := range results {
				content[i] = r.block()
			}
			w.entry("user", map[string]any{}, userMessage{Role: "user", Content: content})
			if len(beside) != 0 {
				w.line(map[string]any{
					"type": "attachment",
					"attachment": map[string]any{
						"type":        "queued_command",
						"prompt":      queuedCommandPrompt(beside),
						"commandMode": "prompt",
						"origin":      map[string]any{"kind": "human"},
						"humanTurn":   true,
					},
				})
				beside = nil
			}
			results = nil
		case len(user) != 0:
			w.entry("user", map[string]any{}, userMessage{Role: "user", Content: user})
			if w.messages == 1 && w.opening != nil {
				for _, e := range w.opening.entries {
					w.attachment(e)
				}
			}
			user = nil
		}
	}
	for _, it := range t.history {
		if len(said) == 0 {
			switch it.GetKind().(type) {
			case *apppb.BridgeItem_Thinking, *apppb.BridgeItem_Assistant, *apppb.BridgeItem_Call:
				anchor = hex.EncodeToString(historyHash.Sum(nil))
			}
		}
		retryItem(historyHash, it)
		switch k := it.GetKind().(type) {
		case *apppb.BridgeItem_User:
			if len(results) != 0 {
				if isToolResultExtra(k.User) {
					reminders = append(reminders, k.User)
				} else {
					beside = append(beside, textBlock{Text: k.User, Type: "text"})
				}
				continue
			}
			if len(user) == 0 {
				flush()
			}
			user = append(user, textBlock{Text: k.User, Type: "text"})
		case *apppb.BridgeItem_Image:
			if len(results) != 0 {
				beside = append(beside, imagePart(k.Image))
				continue
			}
			if len(user) == 0 {
				flush()
			}
			user = append(user, imagePart(k.Image))
		case *apppb.BridgeItem_Thinking:
			if len(said) == 0 {
				flush()
			}
			said = append(said, thinkingBlock{Type: "thinking", Thinking: k.Thinking.GetText(), Signature: k.Thinking.GetSignature()})
		case *apppb.BridgeItem_Assistant:
			if len(said) == 0 {
				flush()
			}
			said = append(said, saidText{Type: "text", Text: k.Assistant})
		case *apppb.BridgeItem_Call:
			if len(said) == 0 {
				flush()
			}
			input := json.RawMessage(k.Call.GetArguments())
			if !json.Valid(input) {
				input = json.RawMessage(`{}`)
			}
			said = append(said, toolUse{Type: "tool_use", ID: k.Call.GetId(), Name: t.name(k.Call.GetName()), Input: input})
		case *apppb.BridgeItem_Result:
			if len(results) == 0 {
				flush()
			}
			results = append(results, &resultEntry{res: k.Result})
		}
	}
	flush()
	return w.buf.Bytes()
}

// The blocks of the messages, their fields in the order Claude Code writes
// them, as it sends them to the model as written.
type (
	textBlock struct {
		Text string `json:"text"`
		Type string `json:"type"`
	}
	saidText struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	imageSource struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      []byte `json:"data"`
	}
	imageBlockOf struct {
		Type   string      `json:"type"`
		Source imageSource `json:"source"`
	}
	thinkingBlock struct {
		Type      string `json:"type"`
		Thinking  string `json:"thinking"`
		Signature string `json:"signature"`
	}
	toolUse struct {
		Type  string          `json:"type"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	}
	resultBlockOf struct {
		ToolUseID string `json:"tool_use_id"`
		Type      string `json:"type"`
		Content   []any  `json:"content"`
		IsError   bool   `json:"is_error,omitempty"`
	}
	userMessage struct {
		Role    string `json:"role"`
		Content []any  `json:"content"`
	}
	assistantMessage struct {
		ID           string         `json:"id"`
		Type         string         `json:"type"`
		Role         string         `json:"role"`
		Model        string         `json:"model"`
		Content      []any          `json:"content"`
		StopReason   *string        `json:"stop_reason"`
		StopSequence *string        `json:"stop_sequence"`
		Usage        map[string]int `json:"usage"`
	}
)

func imagePart(img *apppb.BridgeImage) imageBlockOf {
	return imageBlockOf{Type: "image", Source: imageSource{Type: "base64", MediaType: img.GetMediaType(), Data: img.GetData()}}
}

// queuedCommandPrompt normalizes beside-tool-result blocks to match how live
// Claude Code trims the joined text of an absorbed mid-turn user message.
func queuedCommandPrompt(blocks []any) []any {
	first, last := -1, -1
	for i, b := range blocks {
		if _, ok := b.(textBlock); ok {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first >= 0 {
		tb := blocks[first].(textBlock)
		tb.Text = strings.TrimLeftFunc(tb.Text, unicode.IsSpace)
		blocks[first] = tb
	}
	if last >= 0 {
		tb := blocks[last].(textBlock)
		tb.Text = strings.TrimRightFunc(tb.Text, unicode.IsSpace)
		blocks[last] = tb
	}
	return blocks
}

// resultEntry is a tool's result, with any system reminders said beside it.
type resultEntry struct {
	res   *apppb.BridgeToolResult
	extra []string
}

// block is the result as Claude Code has its model read an MCP tool's.
func (r *resultEntry) block() resultBlockOf {
	text := r.res.GetText()
	if len(r.extra) != 0 {
		text += "\n\n" + strings.Join(r.extra, "\n\n")
	}
	content := []any{}
	if text != "" || len(r.res.GetImages()) == 0 {
		content = append(content, saidText{Type: "text", Text: text})
	}
	for _, img := range r.res.GetImages() {
		content = append(content, imagePart(img))
	}
	return resultBlockOf{ToolUseID: r.res.GetCallId(), Type: "tool_result", Content: content, IsError: r.res.GetError()}
}

type transcriptWriter struct {
	transcriptOf
	parent string
	// n counts the entries, messages the messages.
	n, messages int
	buf         bytes.Buffer
}

// id is an id of the transcript's, derived from its session and the
// entries so far.
func (w *transcriptWriter) id(kind string) string {
	return derived(w.session, kind, strconv.Itoa(w.n))
}

func (w *transcriptWriter) line(fields map[string]any) {
	w.n++
	uuid := w.id("entry")
	var parent any
	if w.parent != "" {
		parent = w.parent
	}
	fields["parentUuid"], fields["isSidechain"], fields["uuid"] = parent, false, uuid
	fields["timestamp"], fields["userType"], fields["entrypoint"] = transcriptTime, "external", "sdk-cli"
	fields["cwd"], fields["sessionId"] = w.work, w.session
	b, _ := json.Marshal(fields)
	w.buf.Write(b)
	w.buf.WriteByte('\n')
	w.parent = uuid
}

func (w *transcriptWriter) entry(kind string, fields map[string]any, message any) {
	w.messages++
	fields["type"], fields["message"] = kind, message
	w.line(fields)
}

// attachment writes one of the opening's, for this session and day.
func (w *transcriptWriter) attachment(raw json.RawMessage) {
	var att map[string]any
	if json.Unmarshal(raw, &att) != nil {
		return
	}
	switch att["type"] {
	case "environment":
		if snap, ok := att["snapshot"].(map[string]any); ok {
			snap["workingDirectory"] = w.work
		}
	case "date":
		att["date"] = w.day
	}
	w.line(map[string]any{"type": "attachment", "attachment": att})
}

// today is the date Claude Code says it is.
func today() string { return time.Now().Format(time.DateOnly) }
