// Package fakeacp is a stand-in agent speaking the Agent Client Protocol,
// for tests. Each prompt's text says what it does:
//
//	run <command>  asks permission, then runs a pretend command
//	wait           works until cancelled
//	gate <file>    answers "Before", then " After" once file exists
//	think <file>   is gate, thinking aloud all the while it waits
//	junk           writes a line that is not JSON
//	huge           writes a message longer than any client takes
//	exit           ends the program
//	anything else  is answered "Heard: <text>"
//
// Sessions it ran are listed and loaded again by replaying them.
package fakeacp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Options shape the agent.
type Options struct {
	// Bare declares no session methods beyond new and prompt.
	Bare bool
	// Meta is initialize's _meta, and Tier session/new's
	// _meta.antigravity.tier.
	Meta json.RawMessage
	Tier json.RawMessage
	// Modes, if set, are offered with each session, the first current.
	Modes []string
	// Models, if set, are offered as the "model" config option.
	Models []string
	// ModelEfforts, if set, overrides the thought_level options offered
	// for each model; an empty slice omits thought_level for that model.
	ModelEfforts map[string][]string
	// EffortID overrides the config option ID for the "thought_level"
	// category (defaulting to "thought_level").
	EffortID string
	// ModelEffortIDs, if set, overrides EffortID for a model, as an agent
	// that offers a model's levels under an option of its own.
	ModelEffortIDs map[string]string
	// FailModel refuses the first choices of a model, as many as it says.
	FailModel map[string]int
	// IgnoreModel takes the choice of this model but runs the one before.
	IgnoreModel string
	// IgnoreEffort takes the choice of this effort but runs the one before.
	IgnoreEffort string
	// OmitEffortOnSet omits thought_level from session/set_config_option replies.
	OmitEffortOnSet bool
	// OmitEffortOnce omits thought_level from only the first session/set_config_option reply.
	OmitEffortOnce bool
	// OmitModelOnSet omits model from session/set_config_option replies.
	OmitModelOnSet bool
	// OmitModelOnce omits model from only the first session/set_config_option reply.
	OmitModelOnce bool
	// ModelDefaultEfforts, if set, overrides the initial effort when a
	// session opens on a model (default "high").
	ModelDefaultEfforts map[string]string
	// EmptyEffort, if true, starts sessions with empty current effort.
	EmptyEffort bool
	// HangModel never answers the choice of this model.
	HangModel string
	// HangModelOnce hangs only the first choice of this model.
	HangModelOnce string
	// GateModel waits for the file named for a model to exist before replying.
	GateModel map[string]string
	// SwitchedModelID, if set, is the model option's ID once a model has
	// been chosen, as an agent whose models each offer a selector of their
	// own.
	SwitchedModelID string
	// Dir, if set, keeps the sessions it ran for the next program.
	Dir string
	// NoResume declares session/load but not session/resume.
	NoResume bool
	// GoesOn makes it, as it loads a session whose last turn was
	// stopped, begin a turn by itself, as some agents do: unless
	// cancelled at once, it runs a tool, writing "went-on" in Dir; once
	// cancelled, it writes "stopped" there.
	GoesOn bool
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type session struct {
	Cwd   string
	Title string
	mode  string
	// Model and Effort are kept, so a session resumed by another program runs them.
	Model  string
	Effort string
	// modelID is the model option's ID; empty, "model".
	modelID string
	Turns   [][2]string // prompt, reply
	// Stopped says its last turn was cancelled.
	Stopped bool
	mcp     json.RawMessage
	cancel  chan struct{}
}

type kept struct {
	Sessions map[string]*session
	Order    []string
	Next     int
}

func (a *agent) keep() {
	if a.o.Dir == "" {
		return
	}
	b, _ := json.Marshal(kept{a.sessions, a.order, a.next})
	_ = os.WriteFile(filepath.Join(a.o.Dir, "sessions.json"), b, 0o600)
}

type agent struct {
	o   Options
	out io.Writer
	wmu sync.Mutex

	mu       sync.Mutex
	sessions map[string]*session
	order    []string
	next     int
	waiting  map[string]chan json.RawMessage // our request id → answer
}

// Serve speaks as the agent on r and w until r ends.
func Serve(r io.Reader, w io.Writer, o Options) error {
	a := &agent{o: o, out: w, sessions: map[string]*session{}, waiting: map[string]chan json.RawMessage{}}
	if o.Dir != "" {
		var k kept
		if b, err := os.ReadFile(filepath.Join(o.Dir, "sessions.json")); err == nil && json.Unmarshal(b, &k) == nil {
			a.sessions, a.order, a.next = k.Sessions, k.Order, k.Next
		}
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var m message
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		if m.Method == "" {
			if a.o.Dir != "" && len(m.ID) > 0 {
				if f, err := os.OpenFile(filepath.Join(a.o.Dir, "answers.log"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err == nil {
					_, _ = f.Write(append(m.ID, '\n'))
					_ = f.Close()
				}
			}
			a.mu.Lock()
			ch := a.waiting[string(m.ID)]
			delete(a.waiting, string(m.ID))
			a.mu.Unlock()
			if ch != nil {
				ch <- m.Result
			}
			continue
		}
		// A cancel or new session is handled in order, before what follows it,
		// so session/new's initial commands notification precedes any follow-up
		// request on the new session.
		if m.Method == "session/cancel" || m.Method == "session/new" {
			a.handle(m)
			continue
		}
		go a.handle(m)
	}
	return sc.Err()
}

func (a *agent) send(v any) {
	b, _ := json.Marshal(v)
	a.wmu.Lock()
	defer a.wmu.Unlock()
	_, _ = a.out.Write(append(b, '\n'))
}

func (a *agent) raw(b []byte) {
	a.wmu.Lock()
	defer a.wmu.Unlock()
	_, _ = a.out.Write(b)
}

func (a *agent) reply(id json.RawMessage, result any) {
	a.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (a *agent) fail(id json.RawMessage, msg string) {
	a.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32000, "message": msg}})
}

func (a *agent) update(sid string, u map[string]any) {
	a.send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": u}})
}

func (a *agent) ask(params any) json.RawMessage {
	a.mu.Lock()
	a.next++
	id := fmt.Sprintf(`"p%d"`, a.next)
	ch := make(chan json.RawMessage, 1)
	a.waiting[id] = ch
	a.mu.Unlock()
	a.send(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "method": "session/request_permission", "params": params})
	return <-ch
}

func (a *agent) handle(m message) {
	var p struct {
		McpServers []json.RawMessage `json:"mcpServers"`
		SessionID  string            `json:"sessionId"`
		Cwd        string            `json:"cwd"`
		ModeID     string            `json:"modeId"`
		ConfigID   string            `json:"configId"`
		Value      string            `json:"value"`
		Prompt     []json.RawMessage `json:"prompt"`
		ClientInfo struct {
			Name string `json:"name"`
		} `json:"clientInfo"`
	}
	_ = json.Unmarshal(m.Params, &p)
	switch m.Method {
	case "initialize":
		caps := map[string]any{"loadSession": !a.o.Bare, "promptCapabilities": map[string]any{"image": true}}
		if !a.o.Bare {
			sc := map[string]any{"list": map[string]any{}, "resume": map[string]any{}, "close": map[string]any{}}
			if a.o.NoResume {
				delete(sc, "resume")
			}
			caps["sessionCapabilities"] = sc
		}
		res := map[string]any{"protocolVersion": 1, "agentCapabilities": caps,
			"agentInfo":   map[string]any{"name": "fake", "version": "1.0.0"},
			"authMethods": []any{}, "_meta": map[string]any{"client": p.ClientInfo.Name}}
		if a.o.Meta != nil {
			res["_meta"] = a.o.Meta
		}
		a.reply(m.ID, res)
	case "session/new":
		a.mu.Lock()
		a.next++
		sid := fmt.Sprintf("s%d", a.next)
		s := &session{Cwd: p.Cwd}
		if len(p.McpServers) > 0 {
			s.mcp = p.McpServers[0]
		}
		if len(a.o.Modes) > 0 {
			s.mode = a.o.Modes[0]
		}
		if len(a.o.Models) > 0 {
			s.Model = a.o.Models[0]
			if !a.o.EmptyEffort {
				s.Effort = "high"
				if def, ok := a.o.ModelDefaultEfforts[s.Model]; ok {
					s.Effort = def
				}
			}
		}
		a.sessions[sid] = s
		a.order = append(a.order, sid)
		a.keep()
		a.mu.Unlock()
		res := a.setup(s)
		res["sessionId"] = sid
		a.reply(m.ID, res)
		a.update(sid, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{map[string]any{"name": "help", "description": "Shows help"}}})
	case "session/load", "session/resume":
		a.mu.Lock()
		s := a.sessions[p.SessionID]
		a.mu.Unlock()
		if s == nil {
			a.fail(m.ID, "no such session")
			return
		}
		if len(p.McpServers) > 0 {
			s.mcp = p.McpServers[0]
		}
		if m.Method == "session/load" {
			for _, t := range s.Turns {
				a.update(p.SessionID, map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": t[0]}})
				a.update(p.SessionID, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": t[1]}})
			}
		}
		a.reply(m.ID, a.setup(s))
		if m.Method == "session/load" && a.o.GoesOn && s.Stopped {
			a.goOn(p.SessionID, s)
		}
	case "session/list":
		a.mu.Lock()
		var list []any
		for i := len(a.order) - 1; i >= 0; i-- {
			s := a.sessions[a.order[i]]
			list = append(list, map[string]any{"sessionId": a.order[i], "cwd": s.Cwd, "title": s.Title, "updatedAt": "2026-11-20T10:00:00Z"})
		}
		a.mu.Unlock()
		a.reply(m.ID, map[string]any{"sessions": list})
	case "session/close":
		if a.o.Dir != "" && p.SessionID != "" {
			if f, err := os.OpenFile(filepath.Join(a.o.Dir, "closed.log"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err == nil {
				_, _ = f.WriteString(p.SessionID + "\n")
				_ = f.Close()
			}
		}
		a.reply(m.ID, map[string]any{})
	case "session/set_mode":
		a.mu.Lock()
		if s := a.sessions[p.SessionID]; s != nil {
			s.mode = p.ModeID
		}
		a.mu.Unlock()
		a.reply(m.ID, map[string]any{})
	case "session/set_config_option":
		a.mu.Lock()
		s := a.sessions[p.SessionID]
		var gateFile string
		if s != nil {
			switch p.ConfigID {
			case modelID(s):
				if a.o.FailModel[p.Value] > 0 {
					a.o.FailModel[p.Value]--
					a.mu.Unlock()
					a.fail(m.ID, "model unavailable for now")
					return
				}
				if p.Value != "" && p.Value == a.o.HangModel {
					if a.o.Dir != "" {
						_ = os.WriteFile(filepath.Join(a.o.Dir, "model.pending"), []byte(p.SessionID), 0o600)
					}
					a.mu.Unlock()
					return
				}
				if p.Value != "" && p.Value == a.o.HangModelOnce {
					a.o.HangModelOnce = ""
					if a.o.Dir != "" {
						_ = os.WriteFile(filepath.Join(a.o.Dir, "model.pending"), []byte(p.SessionID), 0o600)
					}
					a.mu.Unlock()
					return
				}
				gateFile = a.o.GateModel[p.Value]
				if p.Value == "" || p.Value != a.o.IgnoreModel {
					s.Model = p.Value
					a.keep()
				}
				if a.o.SwitchedModelID != "" {
					s.modelID = a.o.SwitchedModelID
				}
			case a.effortID(s.Model):
				if p.Value == "" || p.Value != a.o.IgnoreEffort {
					s.Effort = p.Value
					a.keep()
				}
			default:
				a.mu.Unlock()
				a.fail(m.ID, "unknown config option "+p.ConfigID)
				return
			}
		}
		omitEffort := a.o.OmitEffortOnSet
		if !omitEffort && a.o.OmitEffortOnce {
			omitEffort = true
			a.o.OmitEffortOnce = false
		}
		omitModel := a.o.OmitModelOnSet
		if !omitModel && a.o.OmitModelOnce {
			omitModel = true
			a.o.OmitModelOnce = false
		}
		a.mu.Unlock()
		if s == nil {
			a.fail(m.ID, "no such session")
			return
		}
		if gateFile != "" {
			for {
				if _, err := os.Stat(gateFile); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		a.mu.Lock()
		opts := a.setup(s)["configOptions"]
		a.mu.Unlock()
		if list, ok := opts.([]any); ok && (omitEffort || omitModel) {
			filtered := make([]any, 0, len(list))
			for _, item := range list {
				if m, ok := item.(map[string]any); ok {
					cat, _ := m["category"].(string)
					if omitEffort && cat == "thought_level" {
						continue
					}
					if omitModel && cat == "model" {
						continue
					}
				}
				filtered = append(filtered, item)
			}
			opts = filtered
		}
		a.reply(m.ID, map[string]any{"configOptions": opts})
	case "session/cancel":
		a.mu.Lock()
		if s := a.sessions[p.SessionID]; s != nil && s.cancel != nil {
			close(s.cancel)
			s.cancel = nil
		}
		a.mu.Unlock()
	case "session/prompt":
		a.prompt(m.ID, p.SessionID, p.Prompt)
	default:
		if len(m.ID) > 0 {
			a.send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
		}
	}
}

func modelID(s *session) string {
	if s.modelID != "" {
		return s.modelID
	}
	return "model"
}

func (a *agent) effortID(model string) string {
	if id := a.o.ModelEffortIDs[model]; id != "" {
		return id
	}
	if a.o.EffortID != "" {
		return a.o.EffortID
	}
	return "thought_level"
}

func (a *agent) setup(s *session) map[string]any {
	res := map[string]any{}
	if len(a.o.Modes) > 0 {
		var modes []any
		for _, id := range a.o.Modes {
			modes = append(modes, map[string]any{"id": id, "name": strings.ToUpper(id[:1]) + id[1:]})
		}
		res["modes"] = map[string]any{"currentModeId": s.mode, "availableModes": modes}
	}
	// A saved current value can outlive the last offered option.
	if len(a.o.Models) > 0 || s.Model != "" {
		opts := []any{}
		for _, id := range a.o.Models {
			opts = append(opts, map[string]any{"value": id, "name": strings.ToUpper(id)})
		}
		config := []any{
			map[string]any{"id": modelID(s), "name": "Model", "category": "model", "type": "select", "currentValue": s.Model, "options": opts},
		}
		if a.o.ModelEfforts != nil {
			if list, ok := a.o.ModelEfforts[s.Model]; ok {
				if len(list) > 0 {
					var eopts []any
					for _, e := range list {
						eopts = append(eopts, map[string]any{"value": e, "name": strings.ToUpper(e[:1]) + e[1:]})
					}
					config = append(config, map[string]any{"id": a.effortID(s.Model), "name": "Thinking", "category": "thought_level", "type": "select", "currentValue": s.Effort, "options": eopts})
				}
			} else {
				config = append(config, map[string]any{"id": a.effortID(s.Model), "name": "Thinking", "category": "thought_level", "type": "select", "currentValue": s.Effort,
					"options": []any{map[string]any{"value": "low", "name": "Low"}, map[string]any{"value": "high", "name": "High"}}})
			}
		} else {
			config = append(config, map[string]any{"id": a.effortID(s.Model), "name": "Thinking", "category": "thought_level", "type": "select", "currentValue": s.Effort,
				"options": []any{map[string]any{"value": "low", "name": "Low"}, map[string]any{"value": "high", "name": "High"}}})
		}
		res["configOptions"] = config
	}
	if a.o.Tier != nil {
		res["_meta"] = map[string]any{"antigravity": map[string]any{"tier": a.o.Tier}}
	}
	return res
}

func (a *agent) prompt(id json.RawMessage, sid string, blocks []json.RawMessage) {
	a.mu.Lock()
	s := a.sessions[sid]
	if s == nil {
		a.mu.Unlock()
		a.fail(id, "no such session")
		return
	}
	cancel := make(chan struct{})
	s.cancel = cancel
	a.mu.Unlock()
	var text string
	var images int
	for _, b := range blocks {
		var c struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(b, &c)
		switch c.Type {
		case "text":
			text += c.Text
		case "image":
			images++
		}
	}
	end := func(reason, reply string) {
		a.mu.Lock()
		s.Turns = append(s.Turns, [2]string{text, reply})
		s.Stopped = reason == "cancelled"
		if s.Title == "" {
			s.Title = text
		}
		a.keep()
		a.mu.Unlock()
		a.reply(id, map[string]any{"stopReason": reason, "usage": map[string]any{"inputTokens": 100, "outputTokens": 7, "cachedReadTokens": 40, "totalTokens": 147}})
	}
	verb, rest, _ := strings.Cut(text, " ")
	switch verb {
	case "mcp":
		if rest != "list" {
			a.ask(map[string]any{"sessionId": sid, "toolCall": map[string]any{"toolCallId": "mcp-test", "title": "MCP Tool " + rest, "kind": "execute",
				"rawInput": map[string]any{"ServerName": mcpName(s.mcp), "ToolName": rest, "Arguments": map[string]any{}}}, "options": []any{map[string]any{"optionId": "allow", "name": "Allow", "kind": "allow_once"}}})
		}
		reply, err := runMCP(s.mcp, rest)
		if err != nil {
			a.fail(id, err.Error())
			return
		}
		a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": reply}})
		end("end_turn", reply)
		return
	case "mcp-gate":
		gateFile, tool, _ := strings.Cut(rest, " ")
		a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Before"}})
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			if _, err := os.Stat(gateFile); err == nil {
				break
			}
			select {
			case <-cancel:
				end("cancelled", "Before")
				return
			case <-tick.C:
			}
		}
		reply, err := runMCP(s.mcp, tool)
		if err != nil {
			a.fail(id, err.Error())
			return
		}
		a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": " " + reply}})
		end("end_turn", "Before "+reply)
		return
	case "wait":
		a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Working"}})
		<-cancel
		end("cancelled", "Working")
		return
	case "gate", "think":
		a.update(sid, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Thinking"}})
		a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Before"}})
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			if _, err := os.Stat(rest); err == nil {
				break
			}
			select {
			case <-cancel:
				end("cancelled", "Before")
				return
			case <-tick.C:
				if verb == "think" {
					a.update(sid, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "."}})
				}
			}
		}
		a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": " After"}})
		a.update(sid, map[string]any{"sessionUpdate": "usage_update", "used": 1200, "size": 200000})
		end("end_turn", "Before After")
		return
	case "before-gate":
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			if _, err := os.Stat(rest); err == nil {
				break
			}
			select {
			case <-cancel:
				end("cancelled", "")
				return
			case <-tick.C:
			}
		}
		a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "After"}})
		end("end_turn", "After")
		return
	case "fail-gate":
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			if _, err := os.Stat(rest); err == nil {
				break
			}
			select {
			case <-cancel:
				end("cancelled", "")
				return
			case <-tick.C:
			}
		}
		a.fail(id, "model unavailable")
		return
	case "plan-gate":
		a.update(sid, map[string]any{"sessionUpdate": "plan", "entries": []any{map[string]any{"content": "Step one", "status": "in_progress"}}})
		a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Before"}})
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			if _, err := os.Stat(rest); err == nil {
				break
			}
			select {
			case <-cancel:
				end("cancelled", "Before")
				return
			case <-tick.C:
			}
		}
		a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": " After"}})
		end("end_turn", "Before After")
		return
	case "junk":
		a.raw([]byte("this is not json\n"))
		return
	case "huge":
		a.raw([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + sid + `","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"` + strings.Repeat("x", 17<<20) + `"}}}}` + "\n"))
		return
	case "exit":
		os.Exit(3)
	case "fail":
		a.fail(id, rest)
		return
	case "fail-after":
		a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Partial"}})
		a.fail(id, rest)
		return
	case "run":
		call := "call-" + sid + fmt.Sprint(len(s.Turns))
		input := map[string]any{"command": rest}
		a.update(sid, map[string]any{"sessionUpdate": "tool_call", "toolCallId": call, "title": rest, "kind": "execute", "status": "pending", "rawInput": input})
		answer := a.ask(map[string]any{"sessionId": sid, "toolCall": map[string]any{"toolCallId": call, "title": rest, "kind": "execute", "rawInput": input},
			"options": []any{map[string]any{"optionId": "allow", "name": "Allow", "kind": "allow_once"}, map[string]any{"optionId": "deny", "name": "Deny", "kind": "reject_once"}}})
		var o struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}
		_ = json.Unmarshal(answer, &o)
		if o.Outcome.Outcome == "cancelled" {
			a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": call, "status": "failed"})
			end("cancelled", "")
			return
		}
		if o.Outcome.OptionID != "allow" {
			a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": call, "status": "failed",
				"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "denied"}}}})
			reply := "Not allowed."
			a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": reply}})
			end("end_turn", reply)
			return
		}
		a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": call, "status": "in_progress"})
		a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": call, "status": "completed",
			"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "ran: " + rest}}}})
		reply := "Ran it."
		a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": reply}})
		end("end_turn", reply)
		return
	}
	reply := fmt.Sprintf("Heard: %s", text)
	if len(a.o.Modes) > 0 {
		a.mu.Lock()
		reply += fmt.Sprintf(" [%s %s]", s.mode, s.Model)
		a.mu.Unlock()
	}
	if images > 0 {
		reply += fmt.Sprintf(" (%d images)", images)
	}
	a.update(sid, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Thinking"}})
	half := len(reply) / 2
	a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": reply[:half]}})
	a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": reply[half:]}})
	a.update(sid, map[string]any{"sessionUpdate": "usage_update", "used": 1200, "size": 200000})
	a.update(sid, map[string]any{"sessionUpdate": "session_info_update", "title": "About " + text})
	end("end_turn", reply)
}

// goOn begins a turn by itself in a session it just loaded. As agy does,
// it takes no cancel until its turn has begun, and then a tool call it
// has not run yet ends with the cancel.
func (a *agent) goOn(sid string, s *session) {
	mark := func(name string) { _ = os.WriteFile(filepath.Join(a.o.Dir, name), nil, 0o600) }
	a.update(sid, map[string]any{"sessionUpdate": "usage_update", "used": 10, "size": 1000})
	time.Sleep(100 * time.Millisecond)
	cancel := make(chan struct{})
	a.mu.Lock()
	s.cancel = cancel
	a.mu.Unlock()
	a.update(sid, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "went-on", "title": "Going on", "kind": "execute", "status": "pending"})
	select {
	case <-cancel:
		a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "went-on", "status": "failed"})
		mark("stopped")
	case <-time.After(500 * time.Millisecond):
		a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "went-on", "status": "completed"})
		mark("went-on")
	}
}
