package claude

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

// Claude Code takes a conversation's history only by resuming a
// transcript of it. A run that goes on from no run of its conversation
// starts from one written from the request's own history: the engine's own
// file, written anew each time, the same request giving the same bytes, of
// the entries Claude Code writes itself for such a conversation, each as
// Claude Code writes it, as it sends the model what its transcript holds:
// the messages, what it adds after a session's first message (opening),
// and the note it adds of where it put each image the user gave.

// transcriptTime is when every entry written says it was: the time is not
// the model's to read, and the same history writes the same transcript.
const transcriptTime = "2026-01-01T00:00:00.000Z"

// transcriptOf is what a transcript is written of.
type transcriptOf struct {
	history       []*apppb.BridgeItem
	session, work string
	opening       *opening
	// name is the name the engine offers a requester's tool under; model
	// the one its messages say they are of. Thinking is written as the
	// request has it.
	name  func(string) string
	model string
	// day is the date Claude Code says it is, as the opening tells it.
	day string
}

// transcript writes t, and the images its notes name, under t.work.
func transcript(t transcriptOf) ([]byte, error) {
	w := transcriptWriter{transcriptOf: t}
	var said []any
	var user []any
	var images []*apppb.BridgeImage
	var results []*resultEntry
	flush := func() error {
		switch {
		case len(said) != 0:
			w.entry("assistant", map[string]any{}, assistantMessage{
				ID: "msg_" + w.id("message")[:8], Type: "message", Role: "assistant", Model: t.model,
				Content: said, Usage: map[string]int{"input_tokens": 0, "output_tokens": 0},
			})
			said = nil
		case len(results) != 0:
			content := make([]any, len(results))
			for i, r := range results {
				content[i] = r.block()
			}
			w.entry("user", map[string]any{}, userMessage{Role: "user", Content: content})
			results = nil
		case len(user) != 0:
			w.entry("user", map[string]any{}, userMessage{Role: "user", Content: user})
			if w.messages == 1 && w.opening != nil {
				for _, e := range w.opening.entries {
					if e == nil {
						if err := w.note(images); err != nil {
							return err
						}
						continue
					}
					w.attachment(e)
				}
			} else if err := w.note(images); err != nil {
				return err
			}
			user, images = nil, nil
		}
		return nil
	}
	for _, it := range t.history {
		var err error
		switch k := it.GetKind().(type) {
		case *apppb.BridgeItem_User:
			if len(results) != 0 {
				// Said beside the results: read with the last of them, as a
				// run waiting on them is given it.
				results[len(results)-1].extra = append(results[len(results)-1].extra, k.User)
				continue
			}
			if len(user) == 0 {
				err = flush()
			}
			user = append(user, textBlock{Text: k.User, Type: "text"})
		case *apppb.BridgeItem_Image:
			if len(results) != 0 {
				results[len(results)-1].images = append(results[len(results)-1].images, k.Image)
				continue
			}
			if len(user) == 0 {
				err = flush()
			}
			user = append(user, imagePart(k.Image))
			images = append(images, k.Image)
		case *apppb.BridgeItem_Thinking:
			if len(said) == 0 {
				err = flush()
			}
			said = append(said, thinkingBlock{Type: "thinking", Thinking: k.Thinking.GetText(), Signature: k.Thinking.GetSignature()})
		case *apppb.BridgeItem_Assistant:
			if len(said) == 0 {
				err = flush()
			}
			said = append(said, saidText{Type: "text", Text: k.Assistant})
		case *apppb.BridgeItem_Call:
			if len(said) == 0 {
				err = flush()
			}
			input := json.RawMessage(k.Call.GetArguments())
			if !json.Valid(input) {
				input = json.RawMessage(`{}`)
			}
			said = append(said, toolUse{Type: "tool_use", ID: k.Call.GetId(), Name: t.name(k.Call.GetName()), Input: input})
		case *apppb.BridgeItem_Result:
			if len(results) == 0 {
				err = flush()
			}
			results = append(results, &resultEntry{res: k.Result})
		}
		if err != nil {
			return nil, err
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return w.buf.Bytes(), nil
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

// resultEntry is a tool's result, with what the requester said beside it.
type resultEntry struct {
	res    *apppb.BridgeToolResult
	extra  []string
	images []*apppb.BridgeImage
}

// block is the result as Claude Code has its model read an MCP tool's.
func (r *resultEntry) block() resultBlockOf {
	text := r.res.GetText()
	if len(r.extra) != 0 {
		text += "\n\n" + strings.Join(r.extra, "\n\n")
	}
	content := []any{}
	if text != "" || len(r.res.GetImages())+len(r.images) == 0 {
		content = append(content, saidText{Type: "text", Text: text})
	}
	for _, img := range append(append([]*apppb.BridgeImage{}, r.res.GetImages()...), r.images...) {
		content = append(content, imagePart(img))
	}
	return resultBlockOf{ToolUseID: r.res.GetCallId(), Type: "tool_result", Content: content, IsError: r.res.GetError()}
}

type transcriptWriter struct {
	transcriptOf
	parent string
	// n counts the entries, messages the messages, notes the images noted.
	n, messages, notes int
	buf                bytes.Buffer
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

// note writes the note Claude Code adds of where it put the images the
// user gave, and puts them there, numbered as it numbers them.
func (w *transcriptWriter) note(images []*apppb.BridgeImage) error {
	if len(images) == 0 || w.opening == nil || w.opening.note == "" {
		return nil
	}
	content := make([]any, 0, len(images))
	for _, img := range images {
		w.notes++
		path := w.opening.path(w.work, w.session, w.notes, img.GetMediaType())
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, img.GetData(), 0o600); err != nil {
			return err
		}
		content = append(content, saidText{Type: "text", Text: "[Image: source: " + path + "]"})
	}
	w.line(map[string]any{"type": "user", "isMeta": true, "turnCompanion": true, "message": userMessage{Role: "user", Content: content}})
	return nil
}

// today is the date Claude Code says it is.
func today() string { return time.Now().Format(time.DateOnly) }
