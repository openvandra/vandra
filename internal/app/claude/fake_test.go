package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// The test binary doubles as a fake Claude Code: with fakeEnv set it speaks
// stream-json on stdin and stdout and writes a transcript, choosing what to do
// from the prompt.
const (
	fakeEnv      = "VANDRA_FAKE_CLAUDE"
	fakeProjects = "VANDRA_FAKE_PROJECTS"
	fakeLog      = "VANDRA_FAKE_LOG"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[len(os.Args)-1] == "agent-hold" {
		if agentprocess.RunHolder(os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("VANDRA_FAKE_SLEEP") == "1" {
		time.Sleep(300 * time.Second)
		os.Exit(0)
	}
	if os.Getenv(fakeEngineEnv) == "1" {
		fakeEngine()
		os.Exit(0)
	}
	if os.Getenv(fakeEnv) == "1" {
		fakeClaude()
		os.Exit(0)
	}
	// No test reads the settings of this machine's Claude Code.
	config, err := os.MkdirTemp("", "vandra-claude-config-")
	if err != nil {
		os.Exit(1)
	}
	_ = os.Setenv("CLAUDE_CONFIG_DIR", config)
	code := m.Run()
	_ = os.RemoveAll(config)
	os.Exit(code)
}

type fake struct {
	mode       string // permission mode
	allowFull  bool   // may switch to bypassPermissions
	mu         sync.Mutex
	out        *bufio.Writer
	session    string
	transcript string
	interrupt  chan struct{}
	mcpAnswers chan fakeMCPAnswer
	answers    chan json.RawMessage
	prompt     string // the previous turn's prompt
	// model and effort are as launched; a "stubborn" model is not applied.
	model, effort string
	// steers takes words the user gives a "steerable" turn as it runs; nil
	// while none does.
	steers chan string
	// hook is the callback registered for Stop, empty for none; fire has
	// the wakeup scheduled come due.
	hook        string
	hookAnswers chan json.RawMessage
	fire        chan struct{}
}

func fakeClaude() {
	if root := os.Getenv("SYNTHETIC_PROBE_ROOT"); root != "" {
		checkQuietChild()
		cwd, err := os.Getwd()
		if err != nil || filepath.Dir(cwd) != root {
			os.Exit(23)
		}
	}
	trace := func(event string) {
		if path := os.Getenv("VANDRA_FAKE_ACCOUNT_TRACE"); path != "" {
			f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				os.Exit(4)
			}
			_, _ = fmt.Fprintln(f, event)
			_ = f.Close()
		}
	}
	defer trace("exit")
	if os.Getenv("VANDRA_FAKE_ACCOUNT") == "" {
		_ = os.Setenv("VANDRA_FAKE_ACCOUNT", "null")
	}
	f := &fake{out: bufio.NewWriter(os.Stdout), interrupt: make(chan struct{}, 1), answers: make(chan json.RawMessage, 1), mcpAnswers: make(chan fakeMCPAnswer, frameQueue), hookAnswers: make(chan json.RawMessage, 1), fire: make(chan struct{}, 1)}
	var resume, at string
	fork := false
	for _, a := range os.Args[1:] {
		if v, ok := strings.CutPrefix(a, "--session-id="); ok {
			f.session = v
		}
		if v, ok := strings.CutPrefix(a, "--resume="); ok {
			resume = v
		}
		fork = fork || a == "--fork-session"
		if v, ok := strings.CutPrefix(a, "--resume-session-at="); ok {
			at = v
		}
		f.allowFull = f.allowFull || a == "--allow-dangerously-skip-permissions"
	}
	for i, a := range os.Args[1 : len(os.Args)-1] {
		switch a {
		case "--permission-mode":
			f.mode = os.Args[i+2]
		case "--model":
			f.model = os.Args[i+2]
		case "--effort":
			f.effort = os.Args[i+2]
		}
	}
	if resume != "" && (!fork || f.session == "") {
		f.session = resume
	}
	// As Claude Code does, by the real path whatever PWD says.
	cwd, _ := os.Getwd()
	cwd, _ = filepath.EvalSymlinks(cwd)
	dir := filepath.Join(os.Getenv(fakeProjects), projectFolder(cwd))
	_ = os.MkdirAll(dir, 0o700)
	f.transcript = filepath.Join(dir, f.session+".jsonl")
	if resume != "" && !fork {
		// As Claude Code does, it resumes a transcript moved to another
		// directory's folder where it lies.
		if moved, _ := filepath.Glob(filepath.Join(os.Getenv(fakeProjects), "*", resume+".jsonl")); len(moved) == 1 {
			f.transcript = moved[0]
		}
	}
	if fork {
		// Claude Code copies the original under the new id.
		b, err := os.ReadFile(filepath.Join(dir, resume+".jsonl"))
		if err != nil {
			os.Exit(3)
		}
		if at != "" {
			// Through the entry at, as a truncating resume keeps.
			kept, found := b[:0:0], false
			for _, line := range bytes.SplitAfter(b, []byte("\n")) {
				if !found {
					kept = append(kept, line...)
				}
				var e struct {
					UUID string `json:"uuid"`
				}
				found = found || json.Unmarshal(bytes.TrimSpace(line), &e) == nil && e.UUID == at
			}
			if !found {
				os.Exit(4)
			}
			b = kept
		}
		_ = os.WriteFile(f.transcript, b, 0o600)
	}
	f.log(strings.Join(os.Args[1:], " "))
	for _, k := range []string{"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_USE_BEDROCK"} {
		if v, ok := os.LookupEnv(k); ok {
			f.log("env " + k + "=" + v)
		}
	}

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 1<<20)
	for in.Scan() {
		var msg struct {
			Type      string          `json:"type"`
			RequestID string          `json:"request_id"`
			Request   json.RawMessage `json:"request"`
			Response  struct {
				RequestID string          `json:"request_id"`
				Subtype   string          `json:"subtype"`
				Response  json.RawMessage `json:"response"`
			} `json:"response"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			UUID   string `json:"uuid"`
			Origin struct {
				Kind string `json:"kind"`
			} `json:"origin"`
		}
		if json.Unmarshal(in.Bytes(), &msg) != nil {
			os.Exit(2)
		}
		switch msg.Type {
		case "control_request":
			var req struct {
				Subtype  string `json:"subtype"`
				Mode     string `json:"mode"`
				Model    string `json:"model"`
				Settings struct {
					EffortLevel *string `json:"effortLevel"`
				} `json:"settings"`
				Task string `json:"task_id"`
			}
			_ = json.Unmarshal(msg.Request, &req)
			switch req.Subtype {
			case "initialize":
				trace("initialize")
				go f.initialize(msg.RequestID, msg.Request)
				continue
			case "stop_task":
				f.log("stop task " + req.Task)
				f.write(map[string]any{"type": "system", "subtype": "background_tasks_changed", "session_id": f.session, "tasks": []any{}})
			case "change_commands":
				f.changeCommands()
			case "fire":
				f.fire <- struct{}{}
			case "set_model":
				f.model, f.effort = req.Model, "low"
			case "apply_flag_settings":
				if req.Settings.EffortLevel != nil && *req.Settings.EffortLevel == "refused" {
					f.write(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": msg.RequestID, "error": "invalid effort"}})
					continue
				}
				f.effort = ""
				if req.Settings.EffortLevel != nil {
					f.effort = *req.Settings.EffortLevel
				}
			case "interrupt":
				f.interrupt <- struct{}{}
			case "get_settings":
				applied := f.model
				effort := f.effort
				if effort == "" {
					effort = "medium"
				}
				switch applied {
				case "stubborn":
					applied = "claude-other"
				case "swift":
					// An alias, as Claude Code resolves it.
					applied = "model-swift"
				}
				f.write(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": msg.RequestID,
					"response": map[string]any{"applied": map[string]any{"model": applied, "effort": effort}}}})
				continue
			case "set_permission_mode":
				f.log("set mode " + req.Mode)
				if req.Mode == "bypassPermissions" && !f.allowFull {
					f.write(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": msg.RequestID, "error": "not launched with --dangerously-skip-permissions"}})
					continue
				}
				f.setMode(req.Mode)
			}
			f.write(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": msg.RequestID}})
		case "control_response":
			if strings.HasPrefix(msg.Response.RequestID, "mcp-") {
				if msg.Response.Subtype != "success" {
					os.Exit(5)
				}
				f.mcpAnswers <- fakeMCPAnswer{id: msg.Response.RequestID, response: msg.Response.Response}
				continue
			}
			if strings.HasPrefix(msg.Response.RequestID, "hook-") {
				f.hookAnswers <- msg.Response.Response
				continue
			}
			f.answers <- msg.Response.Response
		case "user":
			trace("turn")
			if msg.Origin.Kind != "human" {
				// Claude Code treats input of another origin as not the
				// user's own turn.
				f.result("success", true, "not a human turn")
				continue
			}
			if msg.Message.Content == "deaf" {
				// Ends the turn, then takes no more input and will not
				// stop when asked.
				signal.Ignore(syscall.SIGTERM)
				f.spawn()
				f.result("success", false, "")
				// Sleeping, not select {}: with no other goroutine the
				// runtime would end the fake as deadlocked.
				time.Sleep(time.Hour)
				os.Exit(0)
			}
			f.mu.Lock()
			steers := f.steers
			f.mu.Unlock()
			if steers != nil {
				// As Claude Code gives the model words typed while it works.
				f.record(map[string]any{"type": "attachment", "uuid": newID(), "sessionId": f.session,
					"attachment": map[string]any{"type": "queued_command", "commandMode": "prompt", "prompt": msg.Message.Content, "source_uuid": msg.UUID}})
				steers <- msg.Message.Content
				continue
			}
			go f.turn(msg.UUID, msg.Message.Content)
		}
	}
}

// ask sends a permission request for tool and logs the answer.
func (f *fake) ask(tool string, input map[string]any, extra map[string]any) {
	req := map[string]any{"subtype": "can_use_tool", "tool_name": tool, "input": input, "tool_use_id": "toolu_" + tool}
	for k, v := range extra {
		req[k] = v
	}
	f.write(map[string]any{"type": "control_request", "request_id": newID(), "request": req})
	f.log("answer " + string(<-f.answers))
}

// spawn starts a command that outlives the turn, as a background shell
// would.
func (f *fake) spawn() {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "VANDRA_FAKE_SLEEP=1")
	if cmd.Start() != nil {
		os.Exit(4)
	}
	f.log("child " + strconv.Itoa(cmd.Process.Pid))
}

func (f *fake) currentMode() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mode
}

func (f *fake) setMode(m string) {
	f.mu.Lock()
	f.mode = m
	f.mu.Unlock()
	f.write(map[string]any{"type": "system", "subtype": "status", "permissionMode": m, "session_id": f.session})
}

func (f *fake) changeCommands() {
	f.write(map[string]any{"type": "system", "subtype": "commands_changed", "commands": []any{
		map[string]any{"name": "inspect", "description": "Inspect changes", "argumentHint": "[target]"},
	}})
}

func (f *fake) write(v any) {
	b, _ := json.Marshal(v)
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _ = f.out.Write(append(b, '\n'))
	_ = f.out.Flush()
}

func (f *fake) record(v any) {
	b, _ := json.Marshal(v)
	file, _ := os.OpenFile(f.transcript, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	_, _ = file.Write(append(b, '\n'))
	_ = file.Close()
}

func (f *fake) log(line string) {
	file, _ := os.OpenFile(os.Getenv(fakeLog), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	_, _ = fmt.Fprintln(file, line)
	_ = file.Close()
}

func (f *fake) event(ev map[string]any) {
	f.write(map[string]any{"type": "stream_event", "uuid": newID(), "session_id": f.session, "parent_tool_use_id": nil, "event": ev})
}

func (f *fake) assistant(uuid, msgID string, block map[string]any) {
	message := map[string]any{"id": msgID, "role": "assistant", "content": []any{block}}
	f.record(map[string]any{"type": "assistant", "uuid": uuid, "sessionId": f.session, "message": message})
	f.write(map[string]any{"type": "assistant", "uuid": uuid, "session_id": f.session, "parent_tool_use_id": nil, "message": message})
}

func (f *fake) result(subtype string, isError bool, text string) {
	f.write(map[string]any{"type": "result", "subtype": subtype, "is_error": isError, "result": text, "session_id": f.session, "uuid": newID()})
}

func (f *fake) turn(userUUID, prompt string) {
	fakeTelemetry()
	if prompt == "after-background" {
		f.write(map[string]any{"type": "command_lifecycle", "command_uuid": userUUID, "state": "queued"})
		f.write(map[string]any{"type": "system", "subtype": "init", "permissionMode": f.currentMode()})
		f.write(map[string]any{"type": "result", "subtype": "success", "num_turns": 0})
		f.write(map[string]any{"type": "command_lifecycle", "command_uuid": userUUID, "state": "started"})
	}
	f.record(map[string]any{"type": "user", "uuid": userUUID, "sessionId": f.session, "message": map[string]any{"role": "user", "content": prompt}})
	f.mu.Lock()
	m := f.mode
	previous := f.prompt
	f.prompt = prompt
	f.mu.Unlock()
	if previous == "wake-pending" && f.finishWake(userUUID, prompt) {
		return
	}
	switch prompt {
	case "managed":
		m = "bypassPermissions" // as if managed settings chose it
	case "no-mode":
		m = "" // as a Claude Code that does not say would
	}
	if prompt == "late-init" {
		// Reports the mode the turn started in only once it has been
		// switched from.
		f.log("started in " + m)
		for f.currentMode() == m {
			time.Sleep(time.Millisecond)
		}
	}
	f.write(map[string]any{"type": "system", "subtype": "init", "permissionMode": m, "session_id": f.session})
	msg := "msg_" + newID()
	f.event(map[string]any{"type": "message_start", "message": map[string]any{"id": msg, "role": "assistant"}})
	if strings.HasPrefix(prompt, "mcp-") {
		f.mcpTurn(prompt, msg)
		return
	}
	if f.wakeupTurn(prompt, msg) {
		return
	}
	switch prompt {
	case "window-small", "window-large":
		n := 128_000
		if prompt == "window-large" {
			n = 1_000_000
		}
		f.write(map[string]any{"type": "assistant", "uuid": newID(), "session_id": f.session, "message": map[string]any{"id": msg, "model": "fake-model"}})
		f.write(map[string]any{"type": "result", "subtype": "success", "session_id": f.session, "modelUsage": map[string]any{"fake-model": map[string]any{"contextWindow": n}}})
	case "background-shell":
		f.write(map[string]any{"type": "system", "subtype": "background_tasks_changed", "session_id": f.session, "tasks": []any{
			map[string]any{"task_type": "local_bash", "task_id": "job", "run_id": "run2"},
			map[string]any{"task_type": "local_agent", "task_id": "helper", "run_id": "run3"},
			map[string]any{"task_type": "local_bash", "task_id": "legacy"},
		}})
		f.result("success", false, "")
	case "monitor", "monitor-wake", "monitor-window":
		if prompt == "monitor-window" {
			f.log("window " + os.Getenv(nativeWindow))
		}
		f.write(map[string]any{"type": "system", "subtype": "background_tasks_changed", "session_id": f.session, "tasks": []any{
			map[string]any{"task_type": "local_bash", "task_id": "watch", "run_id": "run1"},
		}})
		f.result("success", false, "")
		if prompt == "monitor-wake" {
			<-f.fire
			f.write(map[string]any{"type": "system", "subtype": "task_notification", "task_id": "watch", "status": "completed"})
			f.turn(newID(), "news")
		}
	case "monitor-ends":
		f.write(map[string]any{"type": "system", "subtype": "background_tasks_changed", "session_id": f.session, "tasks": []any{}})
		f.result("success", false, "")
	case "housekeeping":
		f.write(map[string]any{"type": "system", "subtype": "background_tasks_changed", "session_id": f.session, "tasks": []any{
			map[string]any{"task_type": "monitor_ws", "task_id": "own", "run_id": "run1", "ambient": true},
		}})
		f.result("success", false, "")
	case "flaky":
		// Retries a request, then compacts, before the request goes through.
		f.write(map[string]any{"type": "system", "subtype": "api_retry", "attempt": 1, "max_retries": 10, "retry_delay_ms": 500,
			"error_status": 529, "error": "server_error", "session_id": f.session, "uuid": newID()})
		f.write(map[string]any{"type": "system", "subtype": "status", "status": "compacting", "session_id": f.session, "uuid": newID()})
		f.write(map[string]any{"type": "system", "subtype": "status", "status": nil, "session_id": f.session, "uuid": newID()})
		f.event(map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_" + newID(), "role": "assistant"}})
		f.result("success", false, "")
	case "limits":
		var info any
		_ = json.Unmarshal([]byte(limitEvent), &info)
		f.write(map[string]any{"type": "rate_limit_event", "rate_limit_info": info})
		f.result("success", false, "")
	case "slow-compact":
		f.result("success", false, "")
	case "/compact", "/compact keep decisions":
		f.write(map[string]any{"type": "system", "subtype": "compact_boundary", "session_id": f.session, "uuid": newID()})
		if previous == "slow-compact" {
			<-f.interrupt
			f.result("error_during_execution", true, "")
			return
		}
		f.record(map[string]any{"type": "user", "uuid": newID(), "sessionId": f.session, "isCompactSummary": true,
			"message": map[string]any{"role": "user", "content": "Synthetic compaction summary."}})
		f.result("success", false, "")
	case "change-commands":
		f.changeCommands()
		f.result("success", false, "")
	case "notify-only", "wake-pending", "wake", "wake-now":
		f.result("success", false, "")
		f.write(map[string]any{"type": "system", "subtype": "task_notification", "task_id": "job", "status": "completed"})
		switch prompt {
		case "notify-only":
			f.log("notified")
			return
		case "wake-pending":
			f.write(map[string]any{"type": "system", "subtype": "init", "permissionMode": m, "session_id": f.session})
			return
		}
		if prompt == "wake" {
			time.Sleep(100 * time.Millisecond)
		}
		f.turn(newID(), "news")
	case "wake-long", "wake-mcp", "wake-denial":
		// Begins a turn on its own after this one: a long one, or one
		// that calls a Node tool before anyone can have followed it.
		f.result("success", false, "")
		time.Sleep(100 * time.Millisecond)
		f.turn(newID(), "news-"+strings.TrimPrefix(prompt, "wake-"))
	case "news-long":
		for range maxIdle + 1 {
			f.assistant(newID(), msg, map[string]any{"type": "text", "text": "working"})
		}
		f.result("success", false, "")
		f.log("long news ended")
	case "news-mcp":
		f.assistant(newID(), msg, map[string]any{"type": "tool_use", "id": "toolu_mcp", "name": "mcp__vandra__echo", "input": map[string]any{"text": "hello"}})
		f.sendMCP("mcp-call-"+newID(), "vandra", "tools/call", json.RawMessage(`"call"`), map[string]any{"name": "echo", "arguments": map[string]any{"text": "hello"}})
		f.log("mcp news called")
		f.readMCP()
		f.result("success", false, "")
	case "die":
		fmt.Fprintln(os.Stderr, strings.Repeat("noise ", 2000))
		fmt.Fprintln(os.Stderr, "Error: session store is corrupt")
		os.Exit(3)
	case "fail-run":
		// As Claude Code reports an error it hit while running the turn.
		f.write(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true,
			"errors": []any{"API Error: 529 overloaded", "retries exhausted"}, "session_id": f.session, "uuid": newID()})
	case "fail-odd":
		f.write(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true,
			"errors": []any{map[string]any{"message": "shape we do not know"}}, "session_id": f.session, "uuid": newID()})
	case "leave-child":
		f.spawn()
		f.result("success", false, "")
	case "approve-plan":
		// The user approved a plan, which leaves plan mode.
		f.setMode("default")
		f.result("success", false, "")
	case "move", "bad-move":
		// Carries on in another session, as after /clear.
		next := "0ea84ff5-bb1c-4c32-804b-7c71473ec452"
		if prompt == "bad-move" {
			next = "../../elsewhere"
		}
		f.mu.Lock()
		f.session = next
		f.mu.Unlock()
		f.result("success", false, "")
	case "quiet":
		// Frames that show nothing, as while hooks run.
		for range 3 {
			f.write(map[string]any{"type": "system", "subtype": "hook_started", "session_id": f.session, "uuid": newID()})
		}
		f.result("success", false, "")
	case "tool-denial":
		f.ask("Bash", map[string]any{"command": "ls"}, nil)
		fallthrough
	case "news-denial", "denial":
		f.result("success", true, `API Error: 401 {"error":{"type":"authentication_error","message":"OAuth token has been revoked. Please run /login for account@private.invalid"}}`)
	case "fail":
		f.result("success", true, "Not logged in · Please run /login")
	case "hang", "interrupt-denial":
		f.event(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
		f.event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "partial"}})
		<-f.interrupt
		if prompt == "interrupt-denial" {
			f.result("error_during_execution", true, "API Error: 401 OAuth token revoked. Please run /login for account@private.invalid")
			return
		}
		f.result("error_during_execution", true, "")
	case "tool", "tool-chatty":
		f.assistant(newID(), msg, map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]any{"command": "ls"}})
		f.write(map[string]any{"type": "control_request", "request_id": newID(), "request": map[string]any{
			"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{"command": "ls"}, "tool_use_id": "toolu_1",
		}})
		if prompt == "tool-chatty" {
			// Says more than its holder keeps while the request waits.
			time.Sleep(200 * time.Millisecond)
			f.write(map[string]any{"type": "system", "subtype": "noise", "text": strings.Repeat("x", 4096)})
			f.log("chattered")
		}
		f.log("answer " + string(<-f.answers))
		result := map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "file.txt"}}}
		uuid := newID()
		f.record(map[string]any{"type": "user", "uuid": uuid, "sessionId": f.session, "message": result})
		f.write(map[string]any{"type": "user", "uuid": uuid, "session_id": f.session, "parent_tool_use_id": nil, "message": result})
		f.result("success", false, "")
	case "steerable":
		// Works until given more words, then answers them.
		steers := make(chan string, 1)
		f.mu.Lock()
		f.steers = steers
		f.mu.Unlock()
		f.log("steerable")
		heard := <-steers
		f.mu.Lock()
		f.steers = nil
		f.mu.Unlock()
		f.assistant(newID(), msg, map[string]any{"type": "text", "text": "heard " + heard})
		f.result("success", false, "")
	case "linger", "linger-long":
		// Shows a little, then finishes after a while.
		f.event(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
		f.event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "partial"}})
		f.log("lingering")
		if prompt == "linger-long" {
			time.Sleep(1500 * time.Millisecond)
		} else {
			time.Sleep(300 * time.Millisecond)
		}
		f.result("success", false, "")
	case "tool-hang":
		// Asks, then keeps at it until interrupted.
		f.write(map[string]any{"type": "control_request", "request_id": newID(), "request": map[string]any{
			"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{"command": "ls"}, "tool_use_id": "toolu_1",
		}})
		f.log("answer " + string(<-f.answers))
		<-f.interrupt
		f.result("error_during_execution", true, "")
	case "stop":
		// As Claude Code ends a turn the user stopped while asked.
		f.ask("Bash", map[string]any{"command": "rm -rf build"}, map[string]any{"decision_reason": "\x1b[1mrm\x1b[0m deletes files"})
		f.result("error_during_execution", true, "")
	case "plan":
		f.ask("ExitPlanMode", map[string]any{"plan": "# Plan\n\nDo it.", "planFilePath": "/p/plan.md"}, nil)
		f.result("success", false, "")
	case "question", "bad-question":
		in := map[string]any{"questions": []any{
			map[string]any{"question": "Which database?", "header": "DB", "multiSelect": false,
				"options": []any{map[string]any{"label": "SQLite", "description": "One file"}, map[string]any{"label": "Postgres", "description": "A server"}}},
			map[string]any{"question": "Which extras?", "header": "Extras", "multiSelect": true,
				"options": []any{map[string]any{"label": "Docs", "description": ""}, map[string]any{"label": "Tests", "description": ""}}},
		}}
		if prompt == "bad-question" {
			in = map[string]any{"questions": []any{}}
		}
		f.ask("AskUserQuestion", in, nil)
		f.result("success", false, "")
	case "cancel-ask":
		id := newID()
		f.write(map[string]any{"type": "control_request", "request_id": id, "request": map[string]any{
			"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{"command": "ls"}, "tool_use_id": "toolu_1",
		}})
		time.Sleep(50 * time.Millisecond)
		f.write(map[string]any{"type": "control_cancel_request", "request_id": id})
		time.Sleep(50 * time.Millisecond)
		select {
		case a := <-f.answers:
			f.log("unexpected answer " + string(a))
		default:
		}
		f.result("success", false, "")
	default:
		// A subagent's frame, which belongs to its own transcript.
		f.write(map[string]any{"type": "assistant", "uuid": newID(), "session_id": f.session, "parent_tool_use_id": "toolu_x",
			"message": map[string]any{"id": "msg_sub", "content": []any{map[string]any{"type": "text", "text": "from a subagent"}}}})
		f.event(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking", "thinking": ""}})
		f.event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "hmm"}})
		f.event(map[string]any{"type": "content_block_stop", "index": 0})
		f.assistant(newID(), msg, map[string]any{"type": "thinking", "thinking": "hmm"})
		f.event(map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "text", "text": ""}})
		reply := "You said: " + prompt
		for i, w := range strings.Fields(reply) {
			if i > 0 {
				w = " " + w
			}
			f.event(map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "text_delta", "text": w}})
		}
		f.event(map[string]any{"type": "content_block_stop", "index": 1})
		f.assistant("final-"+prompt, msg, map[string]any{"type": "text", "text": reply})
		f.event(map[string]any{"type": "message_stop"})
		f.result("success", false, reply)
	}
}

// finishWake finishes the pending turn, taking the new input into it
// unless Claude Code left that input queued for a separate turn.
func (f *fake) finishWake(id, prompt string) bool {
	replay := func(uuid string) {
		f.write(map[string]any{"type": "user", "uuid": uuid, "isReplay": true, "message": map[string]any{"role": "user", "content": prompt}})
	}
	switch prompt {
	case "merged":
		replay(id)
	case "no-replay":
		f.write(map[string]any{"type": "command_lifecycle", "command_uuid": id, "state": "completed"})
	case "separate":
		replay(newID())
		f.write(map[string]any{"type": "command_lifecycle", "command_uuid": id, "state": "queued"})
		f.write(map[string]any{"type": "command_lifecycle", "command_uuid": newID(), "state": "completed"})
	}
	f.assistant("final-news", "msg_news", map[string]any{"type": "text", "text": "You said: news"})
	f.result("success", false, "done")
	return prompt != "separate"
}
