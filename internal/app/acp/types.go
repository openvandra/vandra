package acp

import "encoding/json"

// ProtocolVersion is the version of the Agent Client Protocol spoken here.
const ProtocolVersion = 1

// Implementation names a client or an agent and its version.
type Implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

type InitializeRequest struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
	ClientInfo         *Implementation    `json:"clientInfo,omitempty"`
}

// ClientCapabilities are what the client offers the agent. This client
// offers neither files nor terminals: the agent works with its own.
type ClientCapabilities struct {
	FS       FSCapabilities `json:"fs"`
	Terminal bool           `json:"terminal"`
}

type FSCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type InitializeResponse struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AuthMethods       []AuthMethod      `json:"authMethods,omitempty"`
	AgentInfo         *Implementation   `json:"agentInfo,omitempty"`
	Meta              json.RawMessage   `json:"_meta,omitempty"`
}

type AgentCapabilities struct {
	McpCapabilities     McpCapabilities     `json:"mcpCapabilities"`
	LoadSession         bool                `json:"loadSession"`
	PromptCapabilities  PromptCapabilities  `json:"promptCapabilities"`
	SessionCapabilities SessionCapabilities `json:"sessionCapabilities"`
	Meta                json.RawMessage     `json:"_meta,omitempty"`
}

type McpCapabilities struct {
	HTTP bool `json:"http"`
	SSE  bool `json:"sse"`
}

type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

// SessionCapabilities are the session methods beyond new, load and
// prompt the agent answers: each is present, as an object, or absent.
type SessionCapabilities struct {
	List   *json.RawMessage `json:"list,omitempty"`
	Resume *json.RawMessage `json:"resume,omitempty"`
	Close  *json.RawMessage `json:"close,omitempty"`
}

// CanList, CanResume and CanClose say the agent answers session/list,
// session/resume and session/close.
func (c AgentCapabilities) CanList() bool   { return c.SessionCapabilities.List != nil }
func (c AgentCapabilities) CanResume() bool { return c.SessionCapabilities.Resume != nil }
func (c AgentCapabilities) CanClose() bool  { return c.SessionCapabilities.Close != nil }

type AuthMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// McpServer is one the client asks the agent to connect to.
type McpServer = json.RawMessage

type NewSessionRequest struct {
	Cwd        string      `json:"cwd"`
	McpServers []McpServer `json:"mcpServers"`
}

// LoadSessionRequest is the params of session/load and session/resume.
type LoadSessionRequest struct {
	SessionID  string      `json:"sessionId"`
	Cwd        string      `json:"cwd"`
	McpServers []McpServer `json:"mcpServers"`
}

// SessionSetup is what session/new, session/load and session/resume
// answer; SessionID only for session/new.
type SessionSetup struct {
	SessionID     string             `json:"sessionId,omitempty"`
	Modes         *SessionModeState  `json:"modes,omitempty"`
	Models        *SessionModelState `json:"models,omitempty"`
	ConfigOptions []ConfigOption     `json:"configOptions,omitempty"`
	Meta          json.RawMessage    `json:"_meta,omitempty"`
}

type SessionModeState struct {
	CurrentModeID  string        `json:"currentModeId"`
	AvailableModes []SessionMode `json:"availableModes"`
}

type SessionMode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type SessionModelState struct {
	CurrentModelID  string      `json:"currentModelId"`
	AvailableModels []ModelInfo `json:"availableModels"`
}

type ModelInfo struct {
	ModelID     string `json:"modelId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ConfigOption is a session setting the agent offers, as a model or a
// mode; Type "select" has Options and a string CurrentValue.
type ConfigOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Category     string          `json:"category,omitempty"`
	Type         string          `json:"type"`
	CurrentValue json.RawMessage `json:"currentValue,omitempty"`
	Options      ConfigValues    `json:"options,omitempty"`
}

// Current is a select option's value now; empty for other types.
func (o ConfigOption) Current() string {
	var s string
	_ = json.Unmarshal(o.CurrentValue, &s)
	return s
}

type ConfigValue struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ConfigValues are a select option's values. ACP may send them in
// groups; a group is a heading, not a value, so its values are listed in
// its place.
type ConfigValues []ConfigValue

func (v *ConfigValues) UnmarshalJSON(b []byte) error {
	var entries []struct {
		ConfigValue
		Group   *string       `json:"group"`
		Options []ConfigValue `json:"options"`
	}
	if err := json.Unmarshal(b, &entries); err != nil {
		return err
	}
	out := ConfigValues{}
	for _, e := range entries {
		if e.Group != nil {
			out = append(out, e.Options...)
		} else {
			out = append(out, e.ConfigValue)
		}
	}
	*v = out
	return nil
}

type ListSessionsRequest struct {
	Cwd    string `json:"cwd,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

type ListSessionsResponse struct {
	Sessions   []SessionInfo `json:"sessions"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

type SessionInfo struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Title     string `json:"title,omitempty"`
	// UpdatedAt is an RFC 3339 time.
	UpdatedAt string          `json:"updatedAt,omitempty"`
	Meta      json.RawMessage `json:"_meta,omitempty"`
}

type sessionRef struct {
	SessionID string `json:"sessionId"`
}

type PromptRequest struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

// The reasons a prompt turn stops.
const (
	StopEndTurn   = "end_turn"
	StopMaxTokens = "max_tokens"
	StopMaxTurns  = "max_turn_requests"
	StopRefusal   = "refusal"
	StopCancelled = "cancelled"
)

type PromptResponse struct {
	StopReason string       `json:"stopReason"`
	Usage      *PromptUsage `json:"usage,omitempty"`
}

// PromptUsage is what a turn's requests used, in tokens.
type PromptUsage struct {
	InputTokens       int64 `json:"inputTokens"`
	OutputTokens      int64 `json:"outputTokens"`
	CachedReadTokens  int64 `json:"cachedReadTokens,omitempty"`
	CachedWriteTokens int64 `json:"cachedWriteTokens,omitempty"`
	ThoughtTokens     int64 `json:"thoughtTokens,omitempty"`
	TotalTokens       int64 `json:"totalTokens,omitempty"`
}

// ContentBlock is text, an image, a link to a resource or a resource
// itself, by Type.
type ContentBlock struct {
	Type     string            `json:"type"`
	Text     string            `json:"text,omitempty"`
	Data     string            `json:"data,omitempty"`
	MimeType string            `json:"mimeType,omitempty"`
	URI      string            `json:"uri,omitempty"`
	Name     string            `json:"name,omitempty"`
	Resource *EmbeddedResource `json:"resource,omitempty"`
}

type EmbeddedResource struct {
	URI      string `json:"uri"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// SessionNotification is the params of session/update.
type SessionNotification struct {
	SessionID string        `json:"sessionId"`
	Update    SessionUpdate `json:"update"`
}

// The kinds of session update.
const (
	UpdateUserChunk     = "user_message_chunk"
	UpdateAgentChunk    = "agent_message_chunk"
	UpdateThoughtChunk  = "agent_thought_chunk"
	UpdateToolCall      = "tool_call"
	UpdateToolCallDelta = "tool_call_update"
	UpdatePlan          = "plan"
	UpdateCommands      = "available_commands_update"
	UpdateMode          = "current_mode_update"
	UpdateConfig        = "config_option_update"
	UpdateSessionInfo   = "session_info_update"
	UpdateUsage         = "usage_update"
)

// SessionUpdate is one update, its fields by kind. In a tool call update
// a field left out leaves it as it was.
type SessionUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`
	// Content is a ContentBlock for a chunk and []ToolCallContent for a
	// tool call.
	Content json.RawMessage `json:"content,omitempty"`

	ToolCallID string             `json:"toolCallId,omitempty"`
	Title      *string            `json:"title,omitempty"`
	Kind       *string            `json:"kind,omitempty"`
	Status     *string            `json:"status,omitempty"`
	Locations  []ToolCallLocation `json:"locations,omitempty"`
	RawInput   json.RawMessage    `json:"rawInput,omitempty"`
	RawOutput  json.RawMessage    `json:"rawOutput,omitempty"`

	Entries           []PlanEntry        `json:"entries,omitempty"`
	AvailableCommands []AvailableCommand `json:"availableCommands,omitempty"`
	CurrentModeID     string             `json:"currentModeId,omitempty"`
	ConfigOptions     []ConfigOption     `json:"configOptions,omitempty"`
	UpdatedAt         string             `json:"updatedAt,omitempty"`

	// Used and Size are a usage update's context window, in tokens.
	Used int64 `json:"used,omitempty"`
	Size int64 `json:"size,omitempty"`

	Meta json.RawMessage `json:"_meta,omitempty"`
}

// Chunk is a message chunk's content.
func (u SessionUpdate) Chunk() (ContentBlock, bool) {
	var c ContentBlock
	return c, json.Unmarshal(u.Content, &c) == nil && c.Type != ""
}

// ToolContent is a tool call's content.
func (u SessionUpdate) ToolContent() []ToolCallContent {
	var c []ToolCallContent
	_ = json.Unmarshal(u.Content, &c)
	return c
}

// The statuses of a tool call.
const (
	ToolPending    = "pending"
	ToolInProgress = "in_progress"
	ToolCompleted  = "completed"
	ToolFailed     = "failed"
)

// ToolCallContent is content ("content"), a diff ("diff") or a terminal
// ("terminal") a tool call produced.
type ToolCallContent struct {
	Type       string        `json:"type"`
	Content    *ContentBlock `json:"content,omitempty"`
	Path       string        `json:"path,omitempty"`
	OldText    *string       `json:"oldText,omitempty"`
	NewText    string        `json:"newText,omitempty"`
	TerminalID string        `json:"terminalId,omitempty"`
}

type ToolCallLocation struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

type PlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status"`
}

type AvailableCommand struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description,omitempty"`
	Input       *AvailableCommandInput `json:"input,omitempty"`
}

type AvailableCommandInput struct {
	Hint string `json:"hint,omitempty"`
}

// RequestPermissionRequest is the params of session/request_permission.
type RequestPermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  SessionUpdate      `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

// The kinds of permission option.
const (
	AllowOnce    = "allow_once"
	AllowAlways  = "allow_always"
	RejectOnce   = "reject_once"
	RejectAlways = "reject_always"
)

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// Outcome is the client's answer to a permission request: an option
// selected, or none when OptionID is empty, the request cancelled.
type Outcome struct {
	OptionID string
}

func (o Outcome) MarshalJSON() ([]byte, error) {
	type outcome struct {
		Outcome  string `json:"outcome"`
		OptionID string `json:"optionId,omitempty"`
	}
	in := outcome{Outcome: "cancelled"}
	if o.OptionID != "" {
		in = outcome{Outcome: "selected", OptionID: o.OptionID}
	}
	return json.Marshal(struct {
		Outcome outcome `json:"outcome"`
	}{in})
}

type setModeRequest struct {
	SessionID string `json:"sessionId"`
	ModeID    string `json:"modeId"`
}

type setConfigRequest struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

type setConfigResponse struct {
	ConfigOptions []ConfigOption `json:"configOptions"`
}
