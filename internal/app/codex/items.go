package codex

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// maxText bounds an item's text; the rollout keeps all of it.
	maxText = 256 << 10
	// maxOutput bounds a command's output in an item.
	maxOutput = 64 << 10
	maxTitle  = 512
	// shellTool names Codex's command executions, which have no tool name.
	shellTool = "shell"
)

// Items are built from app-server's items while a turn runs and from the
// rollout's records afterwards; both name an item by the same id, so the
// builders below are the one place each kind is mapped.

func userItem(id, text string, images []*apppb.Image) *apppb.Item {
	return &apppb.Item{Id: id, Kind: &apppb.Item_User{User: &apppb.UserMessage{Text: truncate(text, maxText), Images: images}}}
}

// userPart is a part of a user's message, as either source gives it.
type userPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
	// URL is an image's, as a data: URL; Path a local image's file.
	URL      string `json:"url"`
	ImageURL string `json:"image_url"`
	Path     string `json:"path"`
	// Name is a skill's, which the user asked for as "/name".
	Name string `json:"name"`
}

// maxImageFile bounds the file of a local image read to show it.
const maxImageFile = 32 << 20

// userMessage is the item of a user's message of parts.
func userMessage(id string, content json.RawMessage) *apppb.Item {
	var parts []userPart
	_ = json.Unmarshal(content, &parts)
	var skills []string
	var images []*apppb.Image
	// Text parts apart run on as lines; around an image, as one text it
	// sits in, at its length so far.
	text, texts, afterImage := "", 0, false
	image := func(data []byte) {
		images = append(images, &apppb.Image{Data: data, At: uint32(len(text))})
		afterImage = true
	}
	for _, p := range parts {
		// app-server says "localImage", the rollout "local_image".
		switch strings.ReplaceAll(strings.ToLower(p.Type), "_", "") {
		case "text":
			if texts > 0 && !afterImage {
				text += "\n"
			}
			text += p.Text
			texts++
			afterImage = false
		case "skill":
			skills = append(skills, "/"+p.Name)
		case "image":
			if data, ok := dataURL(cmp.Or(p.URL, p.ImageURL)); ok {
				image(data)
			}
		case "localimage":
			if data, ok := readImage(p.Path); ok {
				image(data)
			}
		}
	}
	if len(skills) > 0 {
		prefix := strings.Join(skills, " ") + " "
		text = strings.TrimSpace(prefix + text)
		// Those before the text stay before it, the skill's name with it.
		for _, im := range images {
			if im.At > 0 {
				im.At = min(im.At+uint32(len(prefix)), uint32(len(text)))
			}
		}
	}
	return userItem(id, text, images)
}

// dataURL decodes a base64 data: URL.
func dataURL(u string) ([]byte, bool) {
	rest, ok := strings.CutPrefix(u, "data:")
	if !ok {
		return nil, false
	}
	_, data, ok := strings.Cut(rest, ";base64,")
	if !ok {
		return nil, false
	}
	b, err := base64.StdEncoding.DecodeString(data)
	return b, err == nil
}

// readImage reads the file of a local image, if it is one of a bounded size.
func readImage(path string) ([]byte, bool) {
	if !filepath.IsAbs(path) {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxImageFile+1))
	return data, err == nil && len(data) <= maxImageFile
}

func agentItem(id, text string) *apppb.Item {
	return &apppb.Item{Id: id, Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: truncate(text, maxText)}}}
}

func reasoningItem(id string, summary, raw []string) *apppb.Item {
	parts := summary
	if len(parts) == 0 {
		parts = raw
	}
	text := strings.Join(parts, "\n\n")
	if text == "" {
		return nil
	}
	return &apppb.Item{Id: id, Kind: &apppb.Item_Reasoning{Reasoning: &apppb.Reasoning{Text: truncate(text, maxText)}}}
}

// command is a command execution, as either source describes it.
type command struct {
	id     string
	title  string
	action string // Codex's guess at what the command does
	status string
	output string
}

// commandItems maps a command to its call and, once it has finished, its
// result. The input is the command as Codex parsed it, which both sources
// give alike; the shell wrapping around it differs between them.
func commandItems(c command) []*apppb.Item {
	input, _ := json.Marshal(map[string]string{"command": c.title})
	call := &apppb.ToolCall{
		CallId: c.id,
		Tool:   shellTool,
		Title:  truncate(c.title, maxTitle),
		Kind:   actionKind(c.action),
		Input:  string(input),
	}
	items := []*apppb.Item{{Id: c.id, Kind: &apppb.Item_ToolCall{ToolCall: call}}}
	if c.status == "" || c.status == "inProgress" || c.status == "in_progress" {
		return items
	}
	r := &apppb.ToolResult{CallId: c.id, Error: c.status != "completed", Output: truncate(c.output, maxOutput)}
	r.OutputTruncated = len(r.Output) < len(c.output)
	return append(items, &apppb.Item{Id: resultID(c.id), Kind: &apppb.Item_ToolResult{ToolResult: r}})
}

func resultID(call string) string { return call + "/result" }

// compactionItem marks a compaction. Codex keeps its summary out of the
// item, and sends none while the turn runs.
func compactionItem(id string) *apppb.Item {
	return &apppb.Item{Id: id, Kind: &apppb.Item_Compaction{Compaction: &apppb.Compaction{}}}
}

// interruptionItem marks where the user interrupted turn.
func interruptionItem(turn string) *apppb.Item {
	return &apppb.Item{Id: turn + "/interrupted", Kind: &apppb.Item_Interruption{Interruption: &apppb.Interruption{}}}
}

func actionKind(action string) apppb.ToolKind {
	switch action {
	case "read":
		return apppb.ToolKind_TOOL_KIND_READ
	case "listFiles", "list_files", "search":
		return apppb.ToolKind_TOOL_KIND_SEARCH
	}
	return apppb.ToolKind_TOOL_KIND_EXECUTE
}

// liveItem is an item as app-server sends it.
type liveItem struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Content json.RawMessage `json:"content"`
	Text    string          `json:"text"`
	Summary []string        `json:"summary"`
	Command string          `json:"command"`
	Actions []struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	} `json:"commandActions"`
	Status  string  `json:"status"`
	Output  *string `json:"aggregatedOutput"`
	Changes []struct {
		Path string `json:"path"`
		Kind struct {
			Type     string `json:"type"`
			MovePath string `json:"move_path"`
		} `json:"kind"`
		Diff string `json:"diff"`
	} `json:"changes"`
	ContentItems []toolContent   `json:"contentItems"`
	Success      *bool           `json:"success"`
	Server       string          `json:"server"`
	Namespace    string          `json:"namespace"`
	Tool         string          `json:"tool"`
	Arguments    json.RawMessage `json:"arguments"`
	Result       json.RawMessage `json:"result"`
	Error        json.RawMessage `json:"error"`
	Query        string          `json:"query"`
	Action       *webAction      `json:"action"`
	// Prompt, Receivers and States are a call about subagents'.
	Prompt    *string  `json:"prompt"`
	Receivers []string `json:"receiverThreadIds"`
	States    map[string]struct {
		Status  string  `json:"status"`
		Message *string `json:"message"`
	} `json:"agentsStates"`
	// Activity, AgentThread and AgentPath are a subagent's activity's.
	Activity    string `json:"kind"`
	AgentThread string `json:"agentThreadId"`
	AgentPath   string `json:"agentPath"`
	// completed marks an item app-server reported finished.
	completed bool
}

func (it liveItem) items() []*apppb.Item {
	if it.ID == "" {
		return nil
	}
	switch it.Type {
	case "collabAgentToolCall":
		return collabItems(it.collab())
	case "subAgentActivity":
		return activityItems(activity{id: it.ID, kind: it.Activity, thread: it.AgentThread, path: it.AgentPath})
	case "userMessage":
		return []*apppb.Item{userMessage(it.ID, it.Content)}
	case "agentMessage":
		return []*apppb.Item{agentItem(it.ID, it.Text)}
	case "reasoning":
		var raw []string
		_ = json.Unmarshal(it.Content, &raw)
		if r := reasoningItem(it.ID, it.Summary, raw); r != nil {
			return []*apppb.Item{r}
		}
	case "commandExecution":
		c := command{id: it.ID, title: it.Command, status: it.Status}
		if len(it.Actions) > 0 {
			c.title, c.action = it.Actions[0].Command, it.Actions[0].Type
		}
		if it.Output != nil {
			c.output = *it.Output
		}
		return commandItems(c)
	case "fileChange":
		var changes []fileChange
		for _, c := range it.Changes {
			changes = append(changes, fileChange{path: c.Path, kind: c.Kind.Type, diff: c.Diff, move: c.Kind.MovePath})
		}
		return patchItems(it.ID, it.Status, changes)
	case "dynamicToolCall":
		return dynamicItems(it.ID, it.Namespace, it.Tool, it.Status, it.Arguments, it.ContentItems, it.Success)
	case "mcpToolCall":
		return mcpItems(it.ID, it.Server, it.Tool, it.Status, it.Arguments, it.Result, mcpError(it.Error))
	case "webSearch":
		return webSearchItems(it.ID, it.Query, it.Action, it.completed)
	case "contextCompaction":
		return []*apppb.Item{compactionItem(it.ID)}
	}
	return nil
}

func (it liveItem) collab() collab {
	c := collab{id: it.ID, tool: it.Tool, status: it.Status, receivers: it.Receivers, states: liveStates(it.States)}
	if it.Prompt != nil {
		c.prompt = *it.Prompt
	}
	return c
}

// truncate cuts s to at most n bytes without splitting a UTF-8 sequence.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xc0 == 0x80 {
		n--
	}
	return s[:n]
}
