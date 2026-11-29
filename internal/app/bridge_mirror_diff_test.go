//go:build bridgereal

package app_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// The differences between what a Claude Code asked a bridge and what the
// engine's Claude Code then asked the model that Claude Code itself
// makes and no switch of 2.1.318 removes; any other is a failure.
const (
	diffBilling     = "system[0]: Claude Code's own billing header, with a fingerprint of the messages it sends"
	diffReserved    = "tools: ToolSearch, which Claude Code keeps for its own, offered as mcp__vandra__ToolSearch"
	diffToolOrder   = "tools: in Claude Code's order, by name"
	diffSystemTurns = "messages: the caller's system messages reach the model as user text"
	diffEnvironment = "messages: Claude Code's own Environment message"
	diffResults     = "messages: tool results as text blocks, without is_error false"
	diffMetadata    = "metadata: Claude Code's own user_id, of its device and session"
	diffEllipsis    = "tools: descriptions with … written ..., as Claude Code's MCP client gives them"
)

// mirrorParams are the request's settings the model reads besides the
// conversation.
var mirrorParams = []string{"model", "max_tokens", "thinking", "output_config", "temperature", "top_p", "top_k", "stop_sequences", "tool_choice", "context_management"}

// environmentLines start the lines Claude Code's Environment message may
// have: of the empty working directory and the platform it runs on, the
// model, the date, and its built-in agents and plugin skill, listed as
// the requester's tools are named Agent and Skill.
var environmentLines = []string{
	"# Environment", "You have been invoked in the following environment:", " - ", "You are powered by the model",
	"Available agent types for the Agent tool:", "- claude: ", "- general-purpose: ",
	"When you launch multiple agents for independent work", "The following skills are available for use with the Skill tool:",
	"- plugin-authoring: ", "Today's date is ",
}

// requestDiff says how the engine's request differs from the caller's.
func requestDiff(caller, engine map[string]any) []string {
	var diffs []string
	add := func(format string, args ...any) {
		if d := fmt.Sprintf(format, args...); !slices.Contains(diffs, d) {
			diffs = append(diffs, d)
		}
	}
	for _, k := range mirrorParams {
		if c, e := canon(caller[k]), canon(engine[k]); c != e {
			add("%s: caller %s, engine %s", k, c, e)
		}
	}
	for k := range engine {
		if _, ok := caller[k]; !ok {
			add("%s: only the engine's", k)
		}
	}
	if c, e := canon(caller["metadata"]), canon(engine["metadata"]); c != e {
		cm, _ := caller["metadata"].(map[string]any)
		em, _ := engine["metadata"].(map[string]any)
		if len(cm) == 1 && len(em) == 1 && cm["user_id"] != nil && em["user_id"] != nil {
			add(diffMetadata)
		} else {
			add("metadata: caller %s, engine %s", c, e)
		}
	}
	cs, es := systemTexts(caller["system"]), systemTexts(engine["system"])
	for i := range max(len(cs), len(es)) {
		c, e := at(cs, i), at(es, i)
		switch {
		case c == e:
		case i == 0 && strings.HasPrefix(c, "x-anthropic-billing-header: cc_version=") && billingRest(c) == billingRest(e):
			add(diffBilling)
		default:
			add("system[%d]: caller %s, engine %s", i, short(c), short(e))
		}
	}
	toolDiff(caller, engine, add)
	messageDiff(blocksOf(caller["messages"]), blocksOf(engine["messages"]), add)
	return diffs
}

// billingRest is a billing header but for its fingerprint.
func billingRest(h string) string {
	version, rest, _ := strings.Cut(strings.TrimPrefix(h, "x-anthropic-billing-header: cc_version="), ";")
	if i := strings.LastIndexByte(version, '.'); i >= 0 {
		version = version[:i]
	}
	return version + rest
}

func toolDiff(caller, engine map[string]any, add func(string, ...any)) {
	callerTools, engineTools := toolsByName(caller["tools"]), toolsByName(engine["tools"])
	var callerOrder, engineOrder []string
	for _, t := range asList(caller["tools"]) {
		callerOrder = append(callerOrder, nameOf(t))
	}
	for _, t := range asList(engine["tools"]) {
		name := nameOf(t)
		if own, ok := strings.CutPrefix(name, "mcp__vandra__"); ok && own == "ToolSearch" {
			add(diffReserved)
			name = own
		}
		engineOrder = append(engineOrder, name)
	}
	for name, c := range callerTools {
		e, ok := engineTools[name]
		if !ok {
			e, ok = engineTools["mcp__vandra__"+name]
		}
		switch {
		case !ok:
			add("tools: %s not offered", name)
		case c["description"] != e["description"] && strings.ReplaceAll(canon(c["description"]), "…", "...") == canon(e["description"]):
			add(diffEllipsis)
		case c["description"] != e["description"]:
			cd, ed := canon(c["description"]), canon(e["description"])
			add("tool %s: description %s, engine %s", name, around(cd, ed), around(ed, cd))
		case canon(c["input_schema"]) != canon(e["input_schema"]):
			add("tool %s: schema %s, engine %s", name, short(canon(c["input_schema"])), short(canon(e["input_schema"])))
		}
	}
	for _, name := range engineOrder {
		if _, ok := callerTools[name]; !ok {
			add("tools: %s only the engine's", name)
		}
	}
	if !slices.Equal(callerOrder, engineOrder) && slices.Equal(slices.Sorted(slices.Values(callerOrder)), slices.Sorted(slices.Values(engineOrder))) {
		add(diffToolOrder)
	}
}

func messageDiff(cm, em []string, add func(string, ...any)) {
	i, j := 0, 0
	for i < len(cm) || j < len(em) {
		c, e := at(cm, i), at(em, j)
		cr, cb, _ := strings.Cut(c, " ")
		er, eb, _ := strings.Cut(e, " ")
		switch {
		case c == e:
			i, j = i+1, j+1
		case cr == "system" && er == "user" && cb == eb:
			add(diffSystemTurns)
			i, j = i+1, j+1
		case er == "system" && environment(eb, add):
			add(diffEnvironment)
			j++
		case sameResult(cb, eb):
			add(diffResults)
			i, j = i+1, j+1
		case sameCall(cb, eb):
			add(diffReserved)
			i, j = i+1, j+1
		default:
			add("messages block %d/%d: caller %s, engine %s", i, j, short(c), short(e))
			i, j = i+1, j+1
		}
	}
}

// environment tells whether block is Claude Code's Environment message,
// saying what in it is more than it may have.
func environment(block string, add func(string, ...any)) bool {
	var b struct{ Text string }
	if json.Unmarshal([]byte(block), &b) != nil || !strings.HasPrefix(b.Text, "# Environment\n") {
		return false
	}
	for _, line := range strings.Split(b.Text, "\n") {
		if strings.TrimSpace(line) != "" && !slices.ContainsFunc(environmentLines, func(p string) bool { return strings.HasPrefix(line, p) }) {
			add("messages: Claude Code's Environment message also says %s", short(line))
		}
	}
	return true
}

// sameResult tells whether two tool results say the same, one's text a
// string, the other's text blocks.
func sameResult(c, e string) bool {
	var cr, er struct {
		ToolUseID string `json:"tool_use_id"`
		Content   json.RawMessage
		IsError   bool `json:"is_error"`
	}
	if json.Unmarshal([]byte(c), &cr) != nil || json.Unmarshal([]byte(e), &er) != nil || cr.ToolUseID == "" || cr.ToolUseID != er.ToolUseID || cr.IsError != er.IsError {
		return false
	}
	return resultText(cr.Content) == resultText(er.Content)
}

func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct{ Type, Text string }
	if json.Unmarshal(raw, &parts) != nil {
		return "\x00" + string(raw)
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type != "text" {
			return "\x00" + string(raw)
		}
		b.WriteString(p.Text)
	}
	return b.String()
}

// sameCall tells whether two calls differ only in ToolSearch's name.
func sameCall(c, e string) bool {
	var cc, ec map[string]any
	if json.Unmarshal([]byte(c), &cc) != nil || json.Unmarshal([]byte(e), &ec) != nil || cc["type"] != "tool_use" || ec["name"] != "mcp__vandra__ToolSearch" {
		return false
	}
	ec["name"] = "ToolSearch"
	return canon(cc) == canon(ec)
}

func at(s []string, i int) string {
	if i < len(s) {
		return s[i]
	}
	return "(none)"
}

// around is a's text where it first differs from b's.
func around(a, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	return fmt.Sprintf("…%s… (%d bytes)", a[max(0, i-60):min(len(a), i+120)], len(a))
}

func short(s string) string {
	if len(s) > 300 {
		return fmt.Sprintf("%s…(%d bytes)", s[:300], len(s))
	}
	return s
}

// canon is v as JSON with sorted keys and without prompt caching marks,
// which say where to cache and not what is asked.
func canon(v any) string {
	if v == nil {
		return "(none)"
	}
	b, _ := json.Marshal(uncached(v))
	return string(b)
}

func uncached(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			if k != "cache_control" {
				out[k] = uncached(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = uncached(val)
		}
		return out
	}
	return v
}

func systemTexts(v any) []string {
	if s, ok := v.(string); ok {
		return []string{s}
	}
	var out []string
	for _, b := range asList(v) {
		if m, ok := b.(map[string]any); ok {
			s, _ := m["text"].(string)
			out = append(out, s)
		}
	}
	return out
}

func toolsByName(v any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, t := range asList(v) {
		if m, ok := t.(map[string]any); ok {
			out[nameOf(m)] = m
		}
	}
	return out
}

func nameOf(t any) string {
	m, _ := t.(map[string]any)
	name, _ := m["name"].(string)
	return name
}

// blocksOf lists a conversation's content blocks, each after its role, a
// message's string content as a text block.
func blocksOf(v any) []string {
	var out []string
	for _, msg := range asList(v) {
		m, _ := msg.(map[string]any)
		role, _ := m["role"].(string)
		if s, ok := m["content"].(string); ok {
			out = append(out, role+" "+canon(map[string]any{"type": "text", "text": s}))
			continue
		}
		for _, b := range asList(m["content"]) {
			out = append(out, role+" "+canon(b))
		}
	}
	return out
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

const (
	// diffSession is the request's session header: the engine's own.
	diffSession = "header x-claude-code-session-id: Claude Code's own session"
	// diffSearchBeta: the engine's Claude Code does no tool search of its
	// own, which would hide the requester's tools behind it.
	diffSearchBeta = "header anthropic-beta: without advanced-tool-use-2025-11-20, as the engine searches no tools of its own"
)

// mirrorHeaders are the headers that say what is asked of the model.
var mirrorHeaders = []string{"anthropic-version", "anthropic-beta", "x-app", "user-agent", "anthropic-dangerous-direct-browser-access", "x-claude-code-session-id"}

// claudeAllowed are the differences a Claude caller's request may show
// through a Claude engine, and more.
func claudeAllowed() []string {
	return []string{diffBilling, diffMetadata, diffSession, diffSearchBeta, diffReserved, diffToolOrder, diffEllipsis, diffSystemTurns, diffEnvironment, diffResults}
}

// messagesDiff compares two Messages API requests and their headers.
func messagesDiff(direct, bridged recorded) []string {
	diffs := requestDiff(direct.body, bridged.body)
	for _, h := range mirrorHeaders {
		d, b := direct.header.Get(h), bridged.header.Get(h)
		switch {
		case d == b:
		case h == "x-claude-code-session-id" && d != "" && b != "":
			diffs = append(diffs, diffSession)
		case h == "anthropic-beta" && slices.Equal(slices.DeleteFunc(strings.Split(d, ","), func(s string) bool { return s == "advanced-tool-use-2025-11-20" }), strings.Split(b, ",")):
			diffs = append(diffs, diffSearchBeta)
		default:
			diffs = append(diffs, "header "+h+": directly "+d+", through the bridge "+b)
		}
	}
	return diffs
}
