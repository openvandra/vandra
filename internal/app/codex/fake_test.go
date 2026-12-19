package codex

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"sync"
	"testing"
	"time"
)

// pipe is an in-memory wire; the fake app-server holds the other end.
type pipe struct {
	in, out chan []byte
	done    chan struct{}
	once    sync.Once
}

func (p *pipe) read(ctx context.Context) ([]byte, error) {
	select {
	case b := <-p.in:
		return b, nil
	case <-p.done:
		return nil, errors.New("closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *pipe) write(ctx context.Context, b []byte) error {
	select {
	case p.out <- b:
		return nil
	case <-p.done:
		return errors.New("closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *pipe) close() error {
	p.once.Do(func() { close(p.done) })
	return nil
}

// server is a fake app-server. Each turn plays the scenario its prompt
// names; see turn.
type server struct {
	t             *testing.T
	p             *pipe
	userAgent     string
	account       any
	accountError  *rpcError
	accountParams []map[string]any
	sandbox       map[string]any // echoed by thread/start; nil echoes the asked-for policy
	// held is the provider a loaded thread keeps, whatever a resume asks,
	// as Codex may; "" applies the one asked.
	held string
	// rateLimits answers account/rateLimits/read; nil fails it.
	rateLimits any

	mu          sync.Mutex
	methods     []string // client requests, in order
	replies     map[string]chan message
	answers     []string         // client replies to server requests
	lists       []map[string]any // thread/list params
	threads     []map[string]any // thread/start, resume and fork params
	turns       []map[string]any // turn/start params
	steers      []map[string]any // turn/steer params
	skillLists  []map[string]any // skills/list params
	skills      []nativeSkill
	skillsError *rpcError
	thread      string
	turnN       int
	inter       chan struct{}
	active      string         // turn in progress
	last        map[string]any // the turn that ended last
	clients     map[string]any // clientUserMessageId by turn
	// startDelay holds back the reply to turn/start, initDelay to initialize.
	startDelay chan struct{}
	initDelay  chan struct{}
	compact    func(message)
	interrupts []map[string]any // turn/interrupt params
}

func newServer(t *testing.T) (*Agent, *server) {
	s := &server{t: t, userAgent: "vandra/0.163.0 (test)", replies: map[string]chan message{}, inter: make(chan struct{}, 1)}
	a := &Agent{Home: t.TempDir()}
	a.dial = func(context.Context) (wire, error) {
		p := &pipe{in: make(chan []byte, 64), out: make(chan []byte, 64), done: make(chan struct{})}
		s.mu.Lock()
		s.p = p
		s.mu.Unlock()
		go s.serve(p)
		return p, nil
	}
	t.Cleanup(a.Close)
	return a, s
}

// conn is the connection made last, which a dial replaces.
func (s *server) conn() *pipe {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.p
}

func (s *server) send(v any) {
	b, _ := json.Marshal(v)
	p := s.conn()
	select {
	case p.in <- b:
	case <-p.done:
	}
}

func (s *server) notify(method string, params map[string]any) {
	params["threadId"] = s.thread
	s.send(map[string]any{"method": method, "params": params})
}

// ask sends a server request and waits for the client's reply.
func (s *server) ask(id, method string, params map[string]any) message {
	ch := s.request(id, method, params)
	select {
	case m := <-ch:
		return m
	case <-s.conn().done:
		return message{}
	}
}

func (s *server) request(id, method string, params map[string]any) <-chan message {
	ch := make(chan message, 1)
	s.mu.Lock()
	s.replies[id] = ch
	s.mu.Unlock()
	params["threadId"] = s.thread
	s.send(map[string]any{"id": json.RawMessage(id), "method": method, "params": params})
	return ch
}

func (s *server) serve(p *pipe) {
	for {
		var b []byte
		select {
		case b = <-p.out:
		case <-p.done:
			return
		}
		var m message
		_ = json.Unmarshal(b, &m)
		if m.Method == "" {
			s.mu.Lock()
			ch := s.replies[string(m.ID)]
			s.answers = append(s.answers, string(m.Result)+string(errText(m)))
			s.mu.Unlock()
			if ch != nil {
				ch <- m
			}
			continue
		}
		if m.ID == nil {
			continue // initialized
		}
		s.mu.Lock()
		s.methods = append(s.methods, m.Method)
		s.mu.Unlock()
		go s.handle(m)
	}
}

func errText(m message) []byte {
	if m.Error == nil {
		return nil
	}
	return []byte("error:" + m.Error.Message)
}

func (s *server) reply(m message, result any) {
	s.send(map[string]any{"id": m.ID, "result": result})
}

func (s *server) handle(m message) {
	var p map[string]any
	_ = json.Unmarshal(m.Params, &p)
	switch m.Method {
	case "initialize":
		capabilities, _ := p["capabilities"].(map[string]any)
		if capabilities["experimentalApi"] != true {
			s.t.Error("initialize did not enable experimentalApi")
		}
		if s.initDelay != nil {
			<-s.initDelay
		}
		s.reply(m, map[string]any{"userAgent": s.userAgent})
	case "account/read":
		s.mu.Lock()
		s.accountParams = append(s.accountParams, p)
		account, failure := s.account, s.accountError
		s.mu.Unlock()
		if failure != nil {
			s.send(map[string]any{"id": m.ID, "error": failure})
			return
		}
		s.reply(m, map[string]any{"account": account, "requiresOpenaiAuth": true})
	case "account/rateLimits/read":
		s.mu.Lock()
		limits := s.rateLimits
		s.mu.Unlock()
		if limits == nil {
			s.send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32600, "message": "codex account authentication required"}})
			return
		}
		s.reply(m, limits)
	case "config/read":
		s.reply(m, map[string]any{"config": map[string]any{"model": "configured", "model_reasoning_effort": nil}})
	case "skills/list":
		s.mu.Lock()
		s.skillLists = append(s.skillLists, p)
		skills, failure := s.skills, s.skillsError
		s.mu.Unlock()
		if failure != nil {
			s.send(map[string]any{"id": m.ID, "error": failure})
			return
		}
		s.reply(m, map[string]any{"data": []any{map[string]any{"cwd": p["cwds"].([]any)[0], "skills": skills, "errors": []any{}}}})
	case "model/list":
		effort := func(id string) map[string]any {
			return map[string]any{"reasoningEffort": id, "description": id + " effort"}
		}
		s.reply(m, map[string]any{"data": []any{
			map[string]any{"model": "preset", "displayName": "Preset", "isDefault": true, "defaultReasoningEffort": "low",
				"supportedReasoningEfforts": []any{effort("low"), effort("high")}},
			map[string]any{"model": "configured", "displayName": "Configured", "defaultReasoningEffort": "medium",
				"supportedReasoningEfforts": []any{effort("medium")}},
		}, "nextCursor": nil})
	case "thread/list":
		s.mu.Lock()
		s.lists = append(s.lists, p)
		s.mu.Unlock()
		if p["cursor"] == nil {
			s.reply(m, map[string]any{"data": []any{
				map[string]any{"id": "t1", "cwd": "/w", "name": nil, "preview": "hello", "updatedAt": 100, "ephemeral": false, "gitInfo": map[string]any{"sha": "abc", "branch": "topic", "originUrl": nil}},
				map[string]any{"id": "t2", "cwd": "/v", "name": "Named", "preview": "hi", "updatedAt": 90, "ephemeral": false, "gitInfo": nil},
				map[string]any{"id": "eph", "cwd": "/v", "preview": "gone", "updatedAt": 80, "ephemeral": true},
			}, "nextCursor": "page-2"})
		} else {
			s.reply(m, map[string]any{"data": []any{
				map[string]any{"id": "t3", "cwd": "/w", "preview": "", "updatedAt": 70},
			}, "nextCursor": nil})
		}
	case "thread/start", "thread/resume", "thread/fork":
		id := "thr-1"
		switch m.Method {
		case "thread/resume":
			id, _ = p["threadId"].(string)
		case "thread/fork":
			id = "fork-of-" + p["threadId"].(string)
		}
		s.thread = id
		sandbox := s.sandbox
		if sandbox == nil {
			sandbox = map[string]map[string]any{
				"workspace-write":    {"type": "workspaceWrite", "writableRoots": []any{}, "networkAccess": false},
				"read-only":          {"type": "readOnly", "networkAccess": false},
				"danger-full-access": {"type": "dangerFullAccess"},
			}[p["sandbox"].(string)]
		}
		s.mu.Lock()
		s.threads = append(s.threads, p)
		status := map[string]any{"type": "idle"}
		if s.active != "" {
			status = map[string]any{"type": "active", "activeFlags": []any{}}
		}
		s.mu.Unlock()
		provider := p["modelProvider"]
		if s.held != "" && m.Method == "thread/resume" {
			provider = s.held
		}
		s.reply(m, map[string]any{
			"thread": map[string]any{"id": id, "status": status}, "cwd": p["cwd"], "approvalPolicy": p["approvalPolicy"], "sandbox": sandbox,
			"modelProvider": provider,
		})
	case "thread/unsubscribe":
		s.reply(m, map[string]any{"status": "unsubscribed"})
	case "thread/turns/list":
		s.mu.Lock()
		data := []any{}
		if s.active != "" {
			data = append(data, map[string]any{"id": s.active, "status": "inProgress"})
		} else if s.last != nil {
			data = append(data, maps.Clone(s.last))
		}
		if len(data) == 1 && p["itemsView"] == "summary" {
			t := data[0].(map[string]any)
			t["items"] = []any{map[string]any{"type": "userMessage", "clientId": s.clients[t["id"].(string)]}}
		}
		s.mu.Unlock()
		s.reply(m, map[string]any{"data": data})
	case "thread/read":
		s.mu.Lock()
		status := "idle"
		if s.active != "" {
			status = "active"
		}
		s.mu.Unlock()
		s.reply(m, map[string]any{"thread": map[string]any{"id": s.thread, "status": map[string]any{"type": status}}})
	case "turn/steer":
		s.mu.Lock()
		s.steers = append(s.steers, p)
		s.mu.Unlock()
		s.reply(m, map[string]any{"turnId": p["expectedTurnId"]})
	case "turn/interrupt":
		s.mu.Lock()
		s.interrupts = append(s.interrupts, p)
		s.mu.Unlock()
		s.reply(m, map[string]any{})
		s.inter <- struct{}{}
	case "thread/compact/start":
		s.compact(m)
	case "turn/start":
		s.mu.Lock()
		s.turnN++
		turn := "turn-" + string(rune('0'+s.turnN))
		s.active = turn
		s.turns = append(s.turns, p)
		if s.clients == nil {
			s.clients = map[string]any{}
		}
		s.clients[turn] = p["clientUserMessageId"]
		delay := s.startDelay
		s.mu.Unlock()
		if delay != nil {
			<-delay
		}
		s.reply(m, map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress"}})
		s.notify("turn/started", map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress"}})
		input, _ := p["input"].([]any)
		var text string
		for _, item := range input {
			if item.(map[string]any)["type"] == "text" {
				text, _ = item.(map[string]any)["text"].(string)
			}
		}
		s.play(turn, text)
	}
}

func (s *server) item(method, turn string, item map[string]any) {
	s.notify(method, map[string]any{"turnId": turn, "item": item})
}

func (s *server) done(turn, status string, errMsg string) {
	t := map[string]any{"id": turn, "status": status}
	if errMsg != "" {
		t["error"] = map[string]any{"message": errMsg}
	}
	s.mu.Lock()
	if s.active == turn {
		s.active = ""
	}
	s.last = t
	s.mu.Unlock()
	s.notify("turn/completed", map[string]any{"turn": t})
}

func (s *server) play(turn, prompt string) {
	user := map[string]any{"type": "userMessage", "id": "u-" + turn, "content": []any{map[string]any{"type": "text", "text": prompt}}}
	s.item("item/started", turn, user)
	s.item("item/completed", turn, user)
	cmd := func(status string, output any) map[string]any {
		return map[string]any{"type": "commandExecution", "id": "call-" + turn, "command": "/bin/bash -lc 'ls'",
			"commandActions": []any{map[string]any{"type": "listFiles", "command": "ls"}}, "status": status, "aggregatedOutput": output}
	}
	switch prompt {
	case "tool", "tool-hang", "tool-twice", "tool-other", "tool-bad":
		s.playTool(turn, prompt)
	case "hi", "/name hi":
		s.item("item/started", "other-turn", map[string]any{"type": "agentMessage", "id": "stray", "text": "not mine"})
		s.item("item/started", turn, map[string]any{"type": "agentMessage", "id": "m-" + turn, "text": ""})
		s.notify("item/agentMessage/delta", map[string]any{"turnId": turn, "itemId": "m-" + turn, "delta": "Hel"})
		s.notify("item/agentMessage/delta", map[string]any{"turnId": turn, "itemId": "m-" + turn, "delta": "lo"})
		s.item("item/completed", turn, map[string]any{"type": "agentMessage", "id": "m-" + turn, "text": "Hello"})
		s.done(turn, "completed", "")
	case "ls":
		s.item("item/started", turn, cmd("inProgress", nil))
		ans := s.ask("0", "item/commandExecution/requestApproval", map[string]any{
			"turnId": turn, "itemId": "call-" + turn, "command": "/bin/bash -lc 'ls'", "cwd": "/w", "reason": "list",
			"commandActions": []any{map[string]any{"command": "ls"}},
		})
		if string(ans.Result) == `{"decision":"cancel"}` {
			s.done(turn, "interrupted", "")
			return
		}
		s.notify("serverRequest/resolved", map[string]any{"requestId": 0})
		s.item("item/completed", turn, cmd("completed", "a.txt\n"))
		s.done(turn, "completed", "")
	case "network":
		s.ask("1", "item/commandExecution/requestApproval", map[string]any{
			"turnId": turn, "itemId": "c", "command": "curl x", "networkApprovalContext": map[string]any{"host": "x"},
		})
		s.ask("2", "item/tool/requestUserInput", map[string]any{"turnId": turn, "itemId": "q", "isBlocking": true, "questions": []any{
			map[string]any{"id": "token", "header": "Token", "question": "API token?", "isOther": true, "isSecret": true, "options": nil},
		}})
		s.done(turn, "completed", "")
	case "question":
		s.ask("3", "item/tool/requestUserInput", map[string]any{"turnId": turn, "itemId": "q", "isBlocking": true, "questions": []any{
			map[string]any{"id": "db", "header": "Database", "question": "Which database?", "isOther": true, "isSecret": false,
				"options": []any{map[string]any{"label": "SQLite", "description": "One file"}, map[string]any{"label": "Postgres", "description": "A server"}}},
			map[string]any{"id": "name", "header": "Name", "question": "Project name?", "isOther": false, "isSecret": false, "options": nil},
		}})
		s.done(turn, "completed", "")
	case "bridge limits":
		s.send(map[string]any{"method": "account/rateLimits/updated", "params": json.RawMessage(limitUpdate)})
		s.done(turn, "completed", "")
	case "quiet":
		// A command's output, each delta a sign of life.
		for range 3 {
			s.notify("item/commandExecution/outputDelta", map[string]any{"turnId": turn, "itemId": "c", "delta": "."})
		}
		s.done(turn, "completed", "")
	case "flaky":
		// Retries its model, then runs a command that prints as it goes.
		s.notify("error", map[string]any{"turnId": turn, "willRetry": true, "error": map[string]any{"message": "stream disconnected"}})
		s.item("item/started", turn, cmd("inProgress", nil))
		s.notify("item/commandExecution/outputDelta", map[string]any{"turnId": turn, "itemId": "call-" + turn, "delta": "one\n"})
		time.Sleep(3 * streamInterval)
		s.notify("item/commandExecution/outputDelta", map[string]any{"turnId": turn, "itemId": "call-" + turn, "delta": "two\n"})
		time.Sleep(3 * streamInterval)
		s.item("item/completed", turn, cmd("completed", "one\ntwo\n"))
		time.Sleep(3 * streamInterval)
		s.done(turn, "completed", "")
	case "stubborn":
		// Ignores interrupts until the test lets it end.
	case "hang", "finish-anyway":
		<-s.inter
		if prompt == "hang" {
			s.done(turn, "interrupted", "")
		} else {
			s.done(turn, "completed", "")
		}
	case "fail":
		s.done(turn, "failed", "model unavailable")
	}
}
