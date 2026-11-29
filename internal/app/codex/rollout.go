package codex

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

var errSkipped = errors.New("codex: record not shown")

// rolloutLine is one record of a rollout file. Items are taken from the
// "item_completed" events, which name items by the ids app-server streams
// them under; the model-level records beside them repeat the same content
// under other ids, and include Codex's own injected context. The plan is
// the exception: it is only in the model-level record of its tool call.
type rolloutLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type   string          `json:"type"`
		Item   json.RawMessage `json:"item"`
		TurnID string          `json:"turn_id"`
		Reason string          `json:"reason"`
		// Response and Usage are a request's, in a token_usage_record.
		Response string      `json:"response_id"`
		Usage    *tokenUsage `json:"usage"`
		// Name, Arguments and CallID are a function call's, in a
		// response_item: only the plan tool's are read.
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
		CallID    string `json:"call_id"`
	} `json:"payload"`
}

type rolloutItem struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Content json.RawMessage `json:"content"`
	Summary []string        `json:"summary_text"`
	Raw     []string        `json:"raw_content"`
	Command []string        `json:"command"`
	Parsed  []struct {
		Type string `json:"type"`
		Cmd  string `json:"cmd"`
	} `json:"parsed_cmd"`
	Status  string `json:"status"`
	Output  string `json:"aggregated_output"`
	Changes map[string]struct {
		Type        string `json:"type"`
		Content     string `json:"content"`
		UnifiedDiff string `json:"unified_diff"`
		MovePath    string `json:"move_path"`
	} `json:"changes"`
	ContentItems []toolContent   `json:"content_items"`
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
	Prompt    string                     `json:"prompt"`
	Receivers []string                   `json:"receiver_thread_ids"`
	States    map[string]json.RawMessage `json:"agents_states"`
	// Activity, AgentThread and AgentPath are a subagent's activity's.
	Activity    string `json:"kind"`
	AgentThread string `json:"agent_thread_id"`
	AgentPath   string `json:"agent_path"`
}

// Project maps one rollout record to items, and marks where the user
// interrupted a turn.
func (a *Agent) Project(line []byte) ([]*apppb.Item, error) {
	var l rolloutLine
	if err := json.Unmarshal(line, &l); err != nil {
		return nil, err
	}
	items, err := l.items(a.noteChild)
	// Some records carry no usable time; their items have none.
	if at, terr := time.Parse(time.RFC3339Nano, l.Timestamp); terr == nil {
		for _, it := range items {
			it.AtMs = at.UnixMilli()
		}
	}
	return items, err
}

// items maps the record, telling spawned of each subagent a call started.
func (l rolloutLine) items(spawned func(call, thread string)) ([]*apppb.Item, error) {
	if l.Type == "token_usage_record" && l.Payload.Usage != nil && l.Payload.Response != "" {
		t := l.Payload.Usage.tokens()
		return []*apppb.Item{{Id: "usage:" + l.Payload.Response, Kind: &apppb.Item_Usage{Usage: &apppb.Usage{
			Input: t.Input, CacheRead: t.CacheRead, CacheWrite: t.CacheWrite + t.CacheWriteHour, Output: t.Output,
		}}}}, nil
	}
	if l.Type == "response_item" && l.Payload.Type == "function_call" && l.Payload.Name == planTool {
		if it := rolloutPlan(l.Payload.CallID, l.Payload.Arguments); it != nil {
			return []*apppb.Item{it}, nil
		}
		return nil, errSkipped
	}
	if l.Type == "event_msg" && l.Payload.Type == "turn_aborted" && l.Payload.Reason == "interrupted" && l.Payload.TurnID != "" {
		return []*apppb.Item{interruptionItem(l.Payload.TurnID)}, nil
	}
	if l.Type != "event_msg" || l.Payload.Type != "item_completed" {
		return nil, errSkipped
	}
	var it rolloutItem
	if err := json.Unmarshal(l.Payload.Item, &it); err != nil {
		return nil, err
	}
	if it.Type == "CollabAgentToolCall" && collabTool(it.Tool) == spawnTool && len(it.Receivers) > 0 {
		spawned(it.ID, it.Receivers[0])
	}
	if it.Type == "SubAgentActivity" && it.Activity == "started" {
		spawned(it.ID, it.AgentThread)
	}
	if items := it.items(); len(items) > 0 {
		return items, nil
	}
	return nil, errSkipped
}

func (it rolloutItem) items() []*apppb.Item {
	if it.ID == "" {
		return nil
	}
	switch it.Type {
	case "UserMessage":
		return []*apppb.Item{userMessage(it.ID, it.Content)}
	case "AgentMessage":
		var parts []userPart
		_ = json.Unmarshal(it.Content, &parts)
		var texts []string
		for _, p := range parts {
			if strings.EqualFold(p.Type, "text") {
				texts = append(texts, p.Text)
			}
		}
		return []*apppb.Item{agentItem(it.ID, strings.Join(texts, ""))}
	case "Reasoning":
		if r := reasoningItem(it.ID, it.Summary, it.Raw); r != nil {
			return []*apppb.Item{r}
		}
	case "CommandExecution":
		c := command{id: it.ID, title: strings.Join(it.Command, " "), status: it.Status, output: it.Output}
		if len(it.Parsed) > 0 {
			c.title, c.action = it.Parsed[0].Cmd, it.Parsed[0].Type
		}
		return commandItems(c)
	case "FileChange":
		var changes []fileChange
		for path, c := range it.Changes {
			diff := c.UnifiedDiff
			if c.Type != "update" {
				diff = c.Content
			}
			changes = append(changes, fileChange{path: path, kind: c.Type, diff: diff, move: c.MovePath})
		}
		return patchItems(it.ID, it.Status, changes)
	case "DynamicToolCall":
		return dynamicItems(it.ID, it.Namespace, it.Tool, it.Status, it.Arguments, it.ContentItems, it.Success)
	case "McpToolCall":
		return mcpItems(it.ID, it.Server, it.Tool, it.Status, it.Arguments, it.Result, mcpError(it.Error))
	case "WebSearch":
		return webSearchItems(it.ID, it.Query, it.Action, true)
	case "ContextCompaction":
		return []*apppb.Item{compactionItem(it.ID)}
	case "SubAgentActivity":
		return activityItems(activity{id: it.ID, kind: it.Activity, thread: it.AgentThread, path: it.AgentPath})
	case "CollabAgentToolCall":
		return collabItems(collab{id: it.ID, tool: it.Tool, status: it.Status, prompt: it.Prompt,
			receivers: it.Receivers, states: rolloutStates(it.States)})
	}
	return nil
}
