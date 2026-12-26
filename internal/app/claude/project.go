package claude

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/openvandra/vandra/internal/apppb"
)

type entry struct {
	Type      string `json:"type"`
	UUID      string `json:"uuid"`
	Sidechain bool   `json:"isSidechain"`
	Meta      bool   `json:"isMeta"`
	Summary   bool   `json:"isCompactSummary"`
	Team      string `json:"teamName"`
	// Origin says who wrote a user entry when it was not the user.
	Origin struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		Model      string          `json:"model"`
		StopReason string          `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
	} `json:"message"`
	// Told is what Claude Code keeps beside a tool's result, as told has it.
	Told json.RawMessage `json:"toolUseResult"`
	// System entries.
	Subtype string          `json:"subtype"`
	Level   string          `json:"level"`
	Text    json.RawMessage `json:"content"`
	Outcome struct {
		Kind string `json:"kind"`
	} `json:"commandOutcome"`
	// Attachment entries: what Claude Code read for the message before.
	Parent     string     `json:"parentUuid"`
	Attachment attachment `json:"attachment"`
}

// attachment is a file Claude Code read for a user message that mentioned
// it ("@path"), of which only an image's is shown, or what it gave the
// model in the middle of a turn, of which a task's news and the user's
// words are.
type attachment struct {
	Type     string `json:"type"`
	Filename string `json:"filename"`
	Mode     string `json:"commandMode"`
	Prompt   any    `json:"prompt"`
	// Source is the id of the message the user's words came in.
	Source  string `json:"source_uuid"`
	Content struct {
		Type string `json:"type"`
		File struct {
			Base64 string `json:"base64"`
		} `json:"file"`
	} `json:"content"`
}

var errSkipped = errors.New("claude: entry not shown")

// Project maps one transcript entry to items: the user's prompts, the
// agent's text, reasoning and tool calls, the tools' results, and what
// Claude Code notes itself (see notes.go). Other entries and blocks have
// no item kind yet.
func (*Agent) Project(line []byte) ([]*apppb.Item, error) {
	var e entry
	if err := json.Unmarshal(line, &e); err != nil {
		return nil, err
	}
	items, err := project(e, false)
	// What the request that wrote it used, once per request: each block of
	// a message repeats it, under the same item id.
	if u := (meter{}).Line(line); len(u) == 1 && !u[0].Subagent && u[0].ID != "" && (err == nil || errors.Is(err, errSkipped)) {
		t := u[0].Tokens
		items = append(items, &apppb.Item{Id: "usage:" + u[0].ID, Kind: &apppb.Item_Usage{Usage: &apppb.Usage{
			Input: t.Input, CacheRead: t.CacheRead, CacheWrite: t.CacheWrite + t.CacheWriteHour + t.CacheWriteUnstated, Output: t.Output,
		}}})
		err = nil
	}
	// An entry without a usable time leaves its items without one.
	if at, terr := time.Parse(time.RFC3339Nano, e.Timestamp); terr == nil {
		for _, it := range items {
			it.AtMs = at.UnixMilli()
		}
	}
	return items, err
}

// project maps an entry to items; a subagent's are skipped unless sub.
func project(e entry, sub bool) ([]*apppb.Item, error) {
	if e.UUID == "" || e.Sidechain != sub || e.Meta || e.Team != "" {
		return nil, errSkipped
	}
	if e.Type == "system" {
		if it := systemNote(e); it != nil {
			return []*apppb.Item{it}, nil
		}
		return nil, errSkipped
	}
	if e.Type == "attachment" {
		if it := attachedImage(e); it != nil {
			return []*apppb.Item{it}, nil
		}
		if items := queuedTask(e); items != nil {
			return items, nil
		}
		if it := queuedPrompt(e); it != nil {
			return []*apppb.Item{it}, nil
		}
		return nil, errSkipped
	}
	var text string
	var blocks []block
	if json.Unmarshal(e.Message.Content, &text) == nil {
		blocks = []block{{Type: "text", Text: text}}
	} else if err := json.Unmarshal(e.Message.Content, &blocks); err != nil {
		return nil, err
	}
	switch e.Type {
	case "user":
		var parts []string
		var results []*apppb.Item
		var images []*apppb.Image
		// Text blocks apart run on as lines; around an image, as one text
		// it sits in, at its length so far.
		text, afterImage := "", false
		for j, b := range blocks {
			switch b.Type {
			case "text":
				if len(parts) > 0 && !afterImage {
					text += "\n"
				}
				text += b.Text
				parts = append(parts, b.Text)
				afterImage = false
			case "image":
				if im := sourceImage(b.Source); im != nil {
					im.At = uint32(len(text))
					images = append(images, im)
					afterImage = true
				}
			case "tool_result":
				if it := toolResult(itemID(e.UUID, j), b, e.Told); it != nil {
					results = append(results, it)
					if stop := taskStopped(itemID(e.UUID, j)+"/stopped", it, e.Told); stop != nil {
						results = append(results, stop)
					}
				}
			}
		}
		// Text beside tool results is Claude Code's, not the user's.
		if len(results) > 0 {
			return results, nil
		}
		if len(images) > 0 {
			return []*apppb.Item{{Id: e.UUID, Kind: &apppb.Item_User{User: &apppb.UserMessage{Text: text, Images: images}}}}, nil
		}
		if len(parts) == 0 {
			return nil, errSkipped
		}
		if e.Summary {
			return []*apppb.Item{compaction(e.UUID, text)}, nil
		}
		if e.Origin.Kind == "task-notification" {
			if items := taskNote(e.UUID, text); items != nil {
				return items, nil
			}
			return nil, errSkipped
		}
		switch it := userNote(e.UUID, text); it {
		case nil:
		case skipped:
			return nil, errSkipped
		default:
			return []*apppb.Item{it}, nil
		}
		return []*apppb.Item{{Id: e.UUID, Kind: &apppb.Item_User{User: &apppb.UserMessage{Text: text}}}}, nil
	case "assistant":
		var items []*apppb.Item
		for j, b := range blocks {
			if it := messageItem(itemID(e.UUID, j), e.Message.Model, b); it != nil {
				items = append(items, it)
			}
		}
		return items, nil
	}
	return nil, errSkipped
}

// attachedImage is an image Claude Code read for the message before, which
// mentioned its path, or nil for any other attachment.
func attachedImage(e entry) *apppb.Item {
	a := e.Attachment
	if a.Type != "file" || a.Content.Type != "image" || a.Filename == "" || e.Parent == "" {
		return nil
	}
	im := sourceImage(&source{Type: "base64", Data: a.Content.File.Base64})
	if im == nil {
		return nil
	}
	return &apppb.Item{Id: e.UUID, Kind: &apppb.Item_User{User: &apppb.UserMessage{
		Text: "@" + a.Filename, Images: []*apppb.Image{im}, AttachedTo: e.Parent,
	}}}
}

// projectFolder names the folder Claude Code keeps a working directory's
// transcripts in: every UTF-16 unit that is not an ASCII letter or digit
// becomes '-', and long names are cut and suffixed with a hash.
func projectFolder(dir string) string {
	var b strings.Builder
	var hash int32
	for _, c := range utf16.Encode([]rune(dir)) {
		hash = hash*31 + int32(c)
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			b.WriteByte(byte(c))
		} else {
			b.WriteByte('-')
		}
	}
	name := b.String()
	if len(name) <= 200 {
		return name
	}
	h := int64(hash)
	if h < 0 {
		h = -h
	}
	return name[:200] + "-" + strconv.FormatInt(h, 36)
}

// queuedTask maps news of a background task that Claude Code gave the
// model while a turn went on, rather than as a message of its own.
func queuedTask(e entry) []*apppb.Item {
	a := e.Attachment
	text, ok := a.Prompt.(string)
	if a.Type != "queued_command" || a.Mode != "task-notification" || !ok {
		return nil
	}
	return taskNote(e.UUID, text)
}

// queuedPrompt maps words the user gave a turn as it ran, which Claude
// Code passed the model between its steps.
func queuedPrompt(e entry) *apppb.Item {
	a := e.Attachment
	if a.Type != "queued_command" || a.Mode != "prompt" {
		return nil
	}
	u := &apppb.UserMessage{Steer: true}
	switch p := a.Prompt.(type) {
	case string:
		u.Text = p
	case []any:
		var parts []string
		for _, b := range p {
			block, _ := b.(map[string]any)
			switch block["type"] {
			case "text":
				if s, ok := block["text"].(string); ok {
					parts = append(parts, s)
				}
			case "image":
				src, _ := block["source"].(map[string]any)
				typ, _ := src["type"].(string)
				data, _ := src["data"].(string)
				if im := sourceImage(&source{Type: typ, Data: data}); im != nil {
					u.Images = append(u.Images, im)
				}
			}
		}
		u.Text = strings.Join(parts, "\n")
	}
	if u.GetText() == "" && len(u.GetImages()) == 0 {
		return nil
	}
	// Named as the message they came in, as the turn showed them.
	id := e.UUID
	if a.Source != "" {
		id = a.Source
	}
	return &apppb.Item{Id: id, Kind: &apppb.Item_User{User: u}}
}
