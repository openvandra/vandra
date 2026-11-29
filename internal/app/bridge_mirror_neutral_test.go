//go:build bridgereal

package app_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// neutral is a model request as either API words it: its settings, the
// system prompt, the tools and the conversation, each a line.
type neutral struct {
	params, system, tools, items []string
	// namespaced is set where tools came in namespaces; hosted lists the
	// tools only the API's own servers run.
	namespaced bool
}

// neutralOf reads a Messages or a Responses API request.
func neutralOf(body map[string]any) neutral {
	if _, ok := body["messages"]; ok {
		return neutralMessages(body)
	}
	return neutralResponses(body)
}

func neutralMessages(body map[string]any) neutral {
	var n neutral
	effort := ""
	if oc, ok := body["output_config"].(map[string]any); ok {
		effort, _ = oc["effort"].(string)
	}
	n.params = []string{"model " + str(body["model"]), "effort " + effort, "max output " + canon(body["max_tokens"])}
	n.system = systemTexts(body["system"])
	for _, t := range asList(body["tools"]) {
		m, _ := t.(map[string]any)
		n.tools = append(n.tools, toolLine(str(m["name"]), str(m["description"]), m["input_schema"]))
	}
	for _, msg := range asList(body["messages"]) {
		m, _ := msg.(map[string]any)
		role := str(m["role"])
		if s, ok := m["content"].(string); ok {
			n.items = append(n.items, role+": "+s)
			continue
		}
		for _, b := range asList(m["content"]) {
			c, _ := b.(map[string]any)
			switch str(c["type"]) {
			case "text":
				n.items = append(n.items, role+": "+str(c["text"]))
			case "tool_use":
				n.items = append(n.items, "call "+str(c["name"])+" "+canon(c["input"]))
			case "tool_result":
				n.items = append(n.items, "result "+codexChunk.ReplaceAllString(resultText(mustJSON(c["content"])), "Chunk ID: …"))
			case "thinking", "redacted_thinking":
			default:
				n.items = append(n.items, role+" "+canon(c))
			}
		}
	}
	return n
}

func neutralResponses(body map[string]any) neutral {
	var n neutral
	effort := ""
	if r, ok := body["reasoning"].(map[string]any); ok {
		effort = str(r["effort"])
	}
	n.params = []string{"model " + str(body["model"]), "effort " + effort, "max output " + canon(body["max_output_tokens"])}
	if s := str(body["instructions"]); s != "" {
		n.system = []string{s}
	}
	for _, t := range asList(body["tools"]) {
		m, _ := t.(map[string]any)
		switch str(m["type"]) {
		case "function":
			n.tools = append(n.tools, toolLine(str(m["name"]), str(m["description"]), m["parameters"]))
		case "namespace":
			// As Messages API callers have them: each tool on its own, named
			// within the namespace.
			for _, inner := range asList(m["tools"]) {
				im, _ := inner.(map[string]any)
				n.tools = append(n.tools, toolLine(str(m["name"])+"__"+str(im["name"]), str(im["description"]), im["parameters"]))
			}
			n.namespaced = true
		default:
			n.tools = append(n.tools, "tool "+str(m["type"])+" "+str(m["name"]))
		}
	}
	for _, it := range asList(body["input"]) {
		m, _ := it.(map[string]any)
		switch str(m["type"]) {
		case "message":
			for _, c := range asList(m["content"]) {
				cm, _ := c.(map[string]any)
				n.items = append(n.items, str(m["role"])+": "+str(cm["text"]))
			}
		case "function_call":
			var args any
			_ = json.Unmarshal([]byte(str(m["arguments"])), &args)
			n.items = append(n.items, "call "+str(m["name"])+" "+canon(args))
		case "function_call_output":
			n.items = append(n.items, "result "+codexChunk.ReplaceAllString(resultText(mustJSON(m["output"])), "Chunk ID: …"))
		case "reasoning":
		default:
			n.items = append(n.items, str(m["type"])+" "+canon(m))
		}
	}
	return n
}

// codexChunk is the id Codex gives each command's output, its own on
// each run, the conversation's two runs alike.
var codexChunk = regexp.MustCompile(`Chunk ID: [0-9a-f]+`)

func toolLine(name, description string, schema any) string {
	return "tool " + name + " " + canon(description) + " " + canon(schema)
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// The differences a Codex caller's request shows through a Claude
// engine, each the Messages API's way, or Claude Code's, with what the
// Responses API asks otherwise.
const (
	diffForeignModel  = "params: the model the caller asked is not a Claude model: Claude Code's own default answers"
	diffDefaultEffort = "params: the caller asked no effort: Claude Code's own default"
	diffDefaultOutput = "params: the caller asked no bound on the answer: Claude Code's own default"
	diffOwnOpening    = "system: Claude Code's own billing header and opening line before the caller's"
	diffDeveloper     = "system: the caller's developer messages before the conversation are the system prompt, joined by blank lines"
	diffNamespace     = "tools: a namespace's tools offered on their own, named <namespace>__<tool>"
	diffHosted        = "tools: tools only the caller's API runs, such as web_search, not offered"
	diffNeutralOrder  = "tools: in Claude Code's order"
)

// claudeOpenings are the lines Claude Code opens its prompt with when
// printing, as the engine does.
var claudeOpenings = map[string]bool{
	"You are a Claude agent, built on Anthropic's Claude Agent SDK.":                                 true,
	"You are Claude Code, Anthropic's official CLI for Claude, running within the Claude Agent SDK.": true,
}

var codexAllowed = []string{diffForeignModel, diffDefaultEffort, diffDefaultOutput, diffOwnOpening, diffDeveloper,
	diffNamespace, diffHosted, diffNeutralOrder, diffEnvironment}

// neutralDiff compares two requests of either API as the model reads
// them, naming each difference the APIs or Claude Code make.
func neutralDiff(direct, bridged recorded) []string {
	d, b := neutralOf(direct.body), neutralOf(bridged.body)
	var diffs []string
	add := func(format string, args ...any) {
		if s := fmt.Sprintf(format, args...); !slices.Contains(diffs, s) {
			diffs = append(diffs, s)
		}
	}
	for i := range max(len(d.params), len(b.params)) {
		dp, bp := at(d.params, i), at(b.params, i)
		switch {
		case dp == bp:
		case strings.HasPrefix(dp, "model ") && !strings.HasPrefix(dp, "model claude-"):
			add(diffForeignModel)
		case dp == "effort ":
			add(diffDefaultEffort)
		case dp == "max output (none)":
			add(diffDefaultOutput)
		default:
			add("params: directly %s, through the bridge %s", dp, bp)
		}
	}
	// The system prompt the caller's developer messages make.
	items, system := d.items, slices.Clone(d.system)
	for len(items) > 0 && strings.HasPrefix(items[0], "developer: ") {
		system = append(system, strings.TrimPrefix(items[0], "developer: "))
		items = items[1:]
	}
	bs := b.system
	if len(bs) >= 2 && strings.HasPrefix(bs[0], "x-anthropic-billing-header: ") && claudeOpenings[bs[1]] && len(d.system) == 0 {
		add(diffOwnOpening)
		bs = bs[2:]
	}
	if len(items) < len(d.items) {
		if len(bs) == 1 && bs[0] == strings.Join(system, "\n\n") {
			add(diffDeveloper)
		} else {
			add("system: directly %s, through the bridge %s", short(strings.Join(system, " | ")), short(strings.Join(bs, " | ")))
		}
	} else if !slices.Equal(system, bs) {
		add("system: directly %s, through the bridge %s", short(strings.Join(system, " | ")), short(strings.Join(bs, " | ")))
	}
	if d.namespaced {
		add(diffNamespace)
	}
	dt, bt := toolNamesOf(d.tools), toolNamesOf(b.tools)
	for name, line := range dt {
		switch {
		case bt[name] == line:
		case strings.HasPrefix(line, "tool web_search") && bt[name] == "":
			add(diffHosted)
		default:
			add("tool %s: directly %s, through the bridge %s", name, short(line), short(bt[name]))
		}
	}
	for name, line := range bt {
		if _, ok := dt[name]; !ok {
			add("tools: only through the bridge %s", short(line))
		}
	}
	if orderDiffers(d.tools, b.tools) {
		add(diffNeutralOrder)
	}
	only, extra := lcsApart(items, b.items)
	for _, s := range only {
		add("messages only directly: %s", short(s))
	}
	for _, s := range extra {
		if text, ok := strings.CutPrefix(s, "system: "); ok && environment(mustString(text), add) {
			add(diffEnvironment)
			continue
		}
		add("messages only through the bridge: %s", short(s))
	}
	return diffs
}

// toolNamesOf is tool lines by name.
func toolNamesOf(lines []string) map[string]string {
	out := map[string]string{}
	for _, l := range lines {
		name, _, _ := strings.Cut(strings.TrimPrefix(l, "tool "), " ")
		out[name] = l
	}
	return out
}

// orderDiffers tells whether the tools both offer come in another order.
func orderDiffers(a, b []string) bool {
	in := func(l []string, s string) bool { return slices.Contains(l, s) }
	var ca, cb []string
	for _, s := range a {
		if in(b, s) {
			ca = append(ca, s)
		}
	}
	for _, s := range b {
		if in(a, s) {
			cb = append(cb, s)
		}
	}
	return !slices.Equal(ca, cb)
}

// mustString is text as a text block's JSON, as environment reads it.
func mustString(text string) string {
	b, _ := json.Marshal(map[string]string{"text": text})
	return string(b)
}

// lcsApart is what of a and of b their longest common subsequence leaves.
func lcsApart(a, b []string) (onlyA, onlyB []string) {
	n, m := len(a), len(b)
	l := make([][]int, n+1)
	for i := range l {
		l[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				l[i][j] = l[i+1][j+1] + 1
			} else {
				l[i][j] = max(l[i+1][j], l[i][j+1])
			}
		}
	}
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			i, j = i+1, j+1
		case l[i+1][j] >= l[i][j+1]:
			onlyA = append(onlyA, a[i])
			i++
		default:
			onlyB = append(onlyB, b[j])
			j++
		}
	}
	return append(onlyA, a[i:]...), append(onlyB, b[j:]...)
}
