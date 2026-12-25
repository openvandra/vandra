package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	// configProvider is model_provider returned by config/read ("" -> "openai").
	configProvider string
	// threadProviders records the modelProvider of each thread for thread/read.
	threadProviders map[string]string
	// readProvider, readID, readStatus, when non-nil, override thread/read fields.
	readProvider *string
	readID       *string
	readPath     string
	readStatus   *string
	readEmpty    bool
	readError    *rpcError
	// resumeStatus, when non-nil, overrides thread/resume's status.type.
	resumeStatus *string
	// onTurnsList, when non-nil, supplies thread/turns/list data.
	onTurnsList func(map[string]any) []any
	// onSkillsList, when non-nil, runs before skills/list replies.
	onSkillsList func()
	// silentSwitchAfterUnload simulates older Codex accepting a new provider
	// on thread/resume once the thread has been unsubscribed.
	silentSwitchAfterUnload bool
	resumeError             *rpcError
	onResume                func(map[string]any) *rpcError
	startError              *rpcError
	turnStartError          *rpcError
	turnStartDrop           bool
	compactError            *rpcError
	compactDrop             bool
	unsubscribeError        *rpcError
	// rateLimits answers account/rateLimits/read; nil fails it.
	rateLimits any

	mu             sync.Mutex
	methods        []string // client requests, in order
	replies        map[string]chan message
	replyCounts    map[string]int
	answers        []string         // client replies to server requests
	lists          []map[string]any // thread/list params
	threads        []map[string]any // thread/start, resume and fork params
	threadMethods  []string         // thread/start, resume and fork methods, in order
	unsubscribed   []string         // thread/unsubscribe threadIds, in order
	turns          []map[string]any // turn/start params
	steers         []map[string]any // turn/steer params
	skillLists     []map[string]any // skills/list params
	skills         []nativeSkill
	skillsError    *rpcError
	thread         string
	threadN        int
	turnN          int
	inter          chan struct{}
	active         string            // turn in progress (single-thread tests)
	activeByThread map[string]string // turn in progress per threadId
	last           map[string]any    // the turn that ended last
	clients        map[string]any    // clientUserMessageId by turn
	// startDelay holds back the reply to turn/start, initDelay to initialize.
	startDelay chan struct{}
	initDelay  chan struct{}
	compact    func(message)
	// unnamed answers turn/start without the turn's id.
	unnamed bool
	// listed, set, is the turn thread/turns/list gives from its second
	// answer on, as one listed before another started; listings counts
	// them, and stale has the first give it too.
	listed   map[string]any
	listings int
	stale    bool
	// read, set, is the thread thread/read answers.
	read map[string]any
	// errored has the thread at systemError, as after any error; one whose
	// turn runs on then lists it as interrupted if masked, as Codex does
	// where it pages a thread's history.
	errored, masked bool
	// ends, set, is the count of interrupts at which the running turn has
	// ended, without a word, as to a client that has not resumed its thread.
	ends int
	// onList, set, is called before thread/turns/list is answered.
	onList func()
	// wasActive has thread/resume answer active, as just before a turn
	// ended.
	wasActive  bool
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
	s.mu.Lock()
	thread := s.thread
	s.mu.Unlock()
	s.notifyThread(thread, method, params)
}

func (s *server) notifyThread(thread, method string, params map[string]any) {
	params["threadId"] = thread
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
	s.mu.Lock()
	thread := s.thread
	s.mu.Unlock()
	return s.requestThread(thread, id, method, params)
}

func (s *server) requestThread(thread, id, method string, params map[string]any) <-chan message {
	ch := make(chan message, 4)
	s.mu.Lock()
	s.replies[id] = ch
	s.mu.Unlock()
	params["threadId"] = thread
	s.send(map[string]any{"id": json.RawMessage(id), "method": method, "params": params})
	return ch
}

func (s *server) replyCount(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replyCounts[id]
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
			id := string(m.ID)
			ch := s.replies[id]
			if s.replyCounts == nil {
				s.replyCounts = map[string]int{}
			}
			s.replyCounts[id]++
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
			s.send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32600, "message": "SECRET-MARKER-123"}})
			return
		}
		s.reply(m, limits)
	case "config/read":
		s.mu.Lock()
		cp := s.configProvider
		s.mu.Unlock()
		cfg := map[string]any{"model": "configured", "model_reasoning_effort": nil}
		if cp != "" {
			cfg["model_provider"] = cp
		}
		s.reply(m, map[string]any{"config": cfg})
	case "skills/list":
		s.mu.Lock()
		s.skillLists = append(s.skillLists, p)
		skills, failure, hook := s.skills, s.skillsError, s.onSkillsList
		s.mu.Unlock()
		if hook != nil {
			hook()
		}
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
		s.mu.Lock()
		s.threads = append(s.threads, p)
		s.threadMethods = append(s.threadMethods, m.Method)
		onResume, resumeErr, startErr := s.onResume, s.resumeError, s.startError
		s.mu.Unlock()
		if m.Method == "thread/resume" {
			if onResume != nil {
				if err := onResume(p); err != nil {
					s.send(map[string]any{"id": m.ID, "error": err})
					return
				}
			} else if resumeErr != nil {
				s.send(map[string]any{"id": m.ID, "error": resumeErr})
				return
			}
		}
		if m.Method == "thread/start" && startErr != nil {
			s.send(map[string]any{"id": m.ID, "error": startErr})
			return
		}
		var id string
		switch m.Method {
		case "thread/start":
			s.mu.Lock()
			s.threadN++
			id = fmt.Sprintf("thr-%d", s.threadN)
			s.mu.Unlock()
		case "thread/resume":
			id, _ = p["threadId"].(string)
		case "thread/fork":
			id = "fork-of-" + p["threadId"].(string)
		}
		sandbox := s.sandbox
		if sandbox == nil {
			sandbox = map[string]map[string]any{
				"workspace-write":    {"type": "workspaceWrite", "writableRoots": []any{}, "networkAccess": false},
				"read-only":          {"type": "readOnly", "networkAccess": false},
				"danger-full-access": {"type": "dangerFullAccess"},
			}[p["sandbox"].(string)]
		}
		s.mu.Lock()
		s.thread = id
		status := map[string]any{"type": "idle"}
		if m.Method != "thread/start" && (s.activeForLocked(id) != "" || s.wasActive) {
			status = map[string]any{"type": "active", "activeFlags": []any{}}
		}
		if m.Method == "thread/start" {
			// A new thread is at rest, with none of the earlier one's errors.
			s.errored = false
		}
		if s.errored {
			status = map[string]any{"type": "systemError"}
		}
		if m.Method == "thread/resume" && s.resumeStatus != nil {
			status = map[string]any{"type": *s.resumeStatus}
		}
		held := s.held
		cp := s.configProvider
		s.mu.Unlock()
		provider := p["modelProvider"]
		if provider == nil || provider == "" {
			provider = cmp.Or(cp, "openai")
		}
		if held != "" && m.Method == "thread/resume" {
			provider = held
		}
		if ps, ok := provider.(string); ok && ps != "" && m.Method != "thread/resume" {
			s.mu.Lock()
			if s.threadProviders == nil {
				s.threadProviders = map[string]string{}
			}
			s.threadProviders[id] = ps
			s.mu.Unlock()
		}
		th := map[string]any{"id": id, "status": status}
		if m.Method == "thread/resume" && s.readPath != "" {
			th["path"] = s.readPath
		}
		s.reply(m, map[string]any{
			"thread": th, "cwd": p["cwd"], "approvalPolicy": p["approvalPolicy"], "sandbox": sandbox,
			"modelProvider": provider,
		})
	case "thread/unsubscribe":
		s.mu.Lock()
		unsubErr := s.unsubscribeError
		if tid, _ := p["threadId"].(string); tid != "" {
			s.unsubscribed = append(s.unsubscribed, tid)
			if s.silentSwitchAfterUnload && unsubErr == nil {
				s.held = ""
			}
		}
		s.mu.Unlock()
		if unsubErr != nil {
			s.send(map[string]any{"id": m.ID, "error": unsubErr})
			return
		}
		s.reply(m, map[string]any{"status": "unsubscribed"})
	case "thread/turns/list":
		tid, _ := p["threadId"].(string)
		s.mu.Lock()
		customList := s.onTurnsList
		s.mu.Unlock()
		if customList != nil {
			s.reply(m, map[string]any{"data": customList(p)})
			return
		}
		s.mu.Lock()
		data := []any{}
		if active := s.activeForLocked(tid); active != "" {
			status := "inProgress"
			if s.errored && s.masked {
				status = "interrupted"
			}
			data = append(data, map[string]any{"id": active, "status": status, "completedAt": nil})
		} else if s.last != nil {
			data = append(data, maps.Clone(s.last))
		}
		if s.listed != nil {
			s.listings++
			if s.stale || s.listings > 1 {
				data = []any{maps.Clone(s.listed)}
			}
		}
		if len(data) == 1 && p["itemsView"] == "summary" {
			t := data[0].(map[string]any)
			t["items"] = []any{map[string]any{"type": "userMessage", "clientId": s.clients[t["id"].(string)]}}
		}
		onList := s.onList
		s.mu.Unlock()
		if onList != nil {
			onList()
		}
		s.reply(m, map[string]any{"data": data})
	case "thread/read":
		tid, _ := p["threadId"].(string)
		s.mu.Lock()
		if tid == "" {
			tid = s.thread
		}
		readErr := s.readError
		readEmpty := s.readEmpty
		replyID := tid
		if s.readID != nil {
			replyID = *s.readID
		}
		replyPath := s.readPath
		status := "idle"
		if s.activeForLocked(tid) != "" {
			status = "active"
		}
		if s.errored {
			status = "systemError"
		}
		if s.readStatus != nil {
			status = *s.readStatus
		}
		var prov string
		switch {
		case s.readProvider != nil:
			prov = *s.readProvider
		case s.held != "":
			prov = s.held
		case s.threadProviders != nil && s.threadProviders[tid] != "":
			prov = s.threadProviders[tid]
		default:
			prov = cmp.Or(s.configProvider, "openai")
		}
		read := s.read
		s.mu.Unlock()
		if read != nil {
			s.reply(m, map[string]any{"thread": read})
			return
		}
		if readErr != nil {
			s.send(map[string]any{"id": m.ID, "error": readErr})
			return
		}
		if readEmpty {
			s.reply(m, map[string]any{})
			return
		}
		th := map[string]any{"id": replyID, "modelProvider": prov, "status": map[string]any{"type": status}}
		if replyPath != "" {
			th["path"] = replyPath
		}
		s.reply(m, map[string]any{"thread": th})
	case "turn/steer":
		s.mu.Lock()
		s.steers = append(s.steers, p)
		s.mu.Unlock()
		s.reply(m, map[string]any{"turnId": p["expectedTurnId"]})
	case "turn/interrupt":
		s.mu.Lock()
		s.interrupts = append(s.interrupts, p)
		tid, _ := p["threadId"].(string)
		if s.ends > 0 && len(s.interrupts) >= s.ends {
			s.active = ""
			delete(s.activeByThread, tid)
		}
		none := s.errored && s.activeForLocked(tid) == ""
		s.mu.Unlock()
		if none {
			s.send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32600, "message": "no active turn to interrupt"}})
			return
		}
		s.reply(m, map[string]any{})
		s.inter <- struct{}{}
	case "thread/compact/start":
		s.mu.Lock()
		compactErr, drop, fn := s.compactError, s.compactDrop, s.compact
		s.mu.Unlock()
		if drop {
			_ = s.conn().close()
			return
		}
		if compactErr != nil {
			s.send(map[string]any{"id": m.ID, "error": compactErr})
			return
		}
		fn(m)
	case "turn/start":
		s.mu.Lock()
		s.turns = append(s.turns, p)
		turnErr, drop := s.turnStartError, s.turnStartDrop
		delay := s.startDelay
		s.mu.Unlock()
		if drop {
			_ = s.conn().close()
			return
		}
		if turnErr != nil {
			s.send(map[string]any{"id": m.ID, "error": turnErr})
			return
		}
		s.mu.Lock()
		s.turnN++
		turn := fmt.Sprintf("turn-%d", s.turnN)
		threadID, _ := p["threadId"].(string)
		if threadID == "" {
			threadID = s.thread
		}
		s.active = turn
		if s.activeByThread == nil {
			s.activeByThread = map[string]string{}
		}
		s.activeByThread[threadID] = turn
		if s.clients == nil {
			s.clients = map[string]any{}
		}
		s.clients[turn] = p["clientUserMessageId"]
		named := turn
		if s.unnamed {
			named = ""
		}
		s.mu.Unlock()
		if delay != nil {
			<-delay
		}
		s.reply(m, map[string]any{"turn": map[string]any{"id": named, "status": "inProgress"}})
		s.notifyThread(threadID, "turn/started", map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress"}})
		input, _ := p["input"].([]any)
		var text string
		for _, item := range input {
			if item.(map[string]any)["type"] == "text" {
				text, _ = item.(map[string]any)["text"].(string)
			}
		}
		s.playThread(threadID, turn, text)
	}
}

func (s *server) item(method, turn string, item map[string]any) {
	s.notify(method, map[string]any{"turnId": turn, "item": item})
}

func (s *server) itemOn(thread, method, turn string, item map[string]any) {
	s.notifyThread(thread, method, map[string]any{"turnId": turn, "item": item})
}

func (s *server) done(turn, status string, errMsg string) {
	s.mu.Lock()
	thread := s.thread
	s.mu.Unlock()
	s.doneOn(thread, turn, status, errMsg)
}

func (s *server) activeForLocked(thread string) string {
	if s.activeByThread != nil {
		if t := s.activeByThread[thread]; t != "" {
			return t
		}
		// Only fall back to s.active when a test set it directly without a thread.
		for _, t := range s.activeByThread {
			if t == s.active {
				return ""
			}
		}
	}
	return s.active
}

func (s *server) doneOn(thread, turn, status, errMsg string) {
	t := map[string]any{"id": turn, "status": status, "completedAt": 1}
	if errMsg != "" {
		t["error"] = map[string]any{"message": errMsg}
	}
	s.mu.Lock()
	if s.active == turn {
		s.active = ""
	}
	if s.activeByThread[thread] == turn {
		delete(s.activeByThread, thread)
	}
	s.last = t
	s.mu.Unlock()
	s.notifyThread(thread, "turn/completed", map[string]any{"turn": t})
}

func (s *server) playThread(thread, turn, prompt string) {
	user := map[string]any{"type": "userMessage", "id": "u-" + turn, "content": []any{map[string]any{"type": "text", "text": prompt}}}
	s.itemOn(thread, "item/started", turn, user)
	s.itemOn(thread, "item/completed", turn, user)
	cmd := func(status string, output any) map[string]any {
		return map[string]any{"type": "commandExecution", "id": "call-" + turn, "command": "/bin/bash -lc 'ls'",
			"commandActions": []any{map[string]any{"type": "listFiles", "command": "ls"}}, "status": status, "aggregatedOutput": output}
	}
	switch prompt {
	case "tool", "tool-hang", "tool-twice", "tool-other", "tool-bad":
		s.playTool(turn, prompt)
	case "hi", "/name hi":
		s.itemOn(thread, "item/started", "other-turn", map[string]any{"type": "agentMessage", "id": "stray", "text": "not mine"})
		s.itemOn(thread, "item/started", turn, map[string]any{"type": "agentMessage", "id": "m-" + turn, "text": ""})
		s.notifyThread(thread, "item/agentMessage/delta", map[string]any{"turnId": turn, "itemId": "m-" + turn, "delta": "Hel"})
		s.notifyThread(thread, "item/agentMessage/delta", map[string]any{"turnId": turn, "itemId": "m-" + turn, "delta": "lo"})
		s.itemOn(thread, "item/completed", turn, map[string]any{"type": "agentMessage", "id": "m-" + turn, "text": "Hello"})
		s.doneOn(thread, turn, "completed", "")
	case "ls":
		s.itemOn(thread, "item/started", turn, cmd("inProgress", nil))
		ans := s.ask("0", "item/commandExecution/requestApproval", map[string]any{
			"turnId": turn, "itemId": "call-" + turn, "command": "/bin/bash -lc 'ls'", "cwd": "/w", "reason": "list",
			"commandActions": []any{map[string]any{"command": "ls"}},
		})
		if string(ans.Result) == `{"decision":"cancel"}` {
			s.doneOn(thread, turn, "interrupted", "")
			return
		}
		s.notifyThread(thread, "serverRequest/resolved", map[string]any{"requestId": 0})
		s.itemOn(thread, "item/completed", turn, cmd("completed", "a.txt\n"))
		s.doneOn(thread, turn, "completed", "")
	case "network":
		s.ask("1", "item/commandExecution/requestApproval", map[string]any{
			"turnId": turn, "itemId": "c", "command": "curl x", "networkApprovalContext": map[string]any{"host": "x"},
		})
		s.ask("2", "item/tool/requestUserInput", map[string]any{"turnId": turn, "itemId": "q", "isBlocking": true, "questions": []any{
			map[string]any{"id": "token", "header": "Token", "question": "API token?", "isOther": true, "isSecret": true, "options": nil},
		}})
		s.doneOn(thread, turn, "completed", "")
	case "question":
		s.ask("3", "item/tool/requestUserInput", map[string]any{"turnId": turn, "itemId": "q", "isBlocking": true, "questions": []any{
			map[string]any{"id": "db", "header": "Database", "question": "Which database?", "isOther": true, "isSecret": false,
				"options": []any{map[string]any{"label": "SQLite", "description": "One file"}, map[string]any{"label": "Postgres", "description": "A server"}}},
			map[string]any{"id": "name", "header": "Name", "question": "Project name?", "isOther": false, "isSecret": false, "options": nil},
		}})
		s.doneOn(thread, turn, "completed", "")
	case "bridge limits":
		s.send(map[string]any{"method": "account/rateLimits/updated", "params": json.RawMessage(limitUpdate)})
		s.doneOn(thread, turn, "completed", "")
	case "quiet":
		// A command's output, each delta a sign of life.
		for range 3 {
			s.notifyThread(thread, "item/commandExecution/outputDelta", map[string]any{"turnId": turn, "itemId": "c", "delta": "."})
		}
		s.doneOn(thread, turn, "completed", "")
	case "flaky":
		// Retries its model, then runs a command that prints as it goes.
		s.notifyThread(thread, "error", map[string]any{"turnId": turn, "willRetry": true, "error": map[string]any{"message": "stream disconnected"}})
		s.itemOn(thread, "item/started", turn, cmd("inProgress", nil))
		s.notifyThread(thread, "item/commandExecution/outputDelta", map[string]any{"turnId": turn, "itemId": "call-" + turn, "delta": "one\n"})
		time.Sleep(3 * streamInterval)
		s.notifyThread(thread, "item/commandExecution/outputDelta", map[string]any{"turnId": turn, "itemId": "call-" + turn, "delta": "two\n"})
		time.Sleep(3 * streamInterval)
		s.itemOn(thread, "item/completed", turn, cmd("completed", "one\ntwo\n"))
		time.Sleep(3 * streamInterval)
		s.doneOn(thread, turn, "completed", "")
	case "stubborn":
		// Ignores interrupts until the test lets it end.
	case "hang", "finish-anyway":
		<-s.inter
		if prompt == "hang" {
			s.doneOn(thread, turn, "interrupted", "")
		} else {
			s.doneOn(thread, turn, "completed", "")
		}
	case "fail":
		s.doneOn(thread, turn, "failed", "model unavailable")
	}
}
