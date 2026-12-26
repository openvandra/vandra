package claude

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

// show renders an item's content as "kind:text".
func show(it *apppb.Item) string {
	switch k := it.GetKind().(type) {
	case *apppb.Item_User:
		out := "user:" + k.User.GetText()
		if to := k.User.GetAttachedTo(); to != "" {
			out += "(to " + to + ")"
		}
		if k.User.GetSteer() {
			out += "(steer)"
		}
		for _, im := range k.User.GetImages() {
			out += fmt.Sprintf("[image %q]", im.GetData())
		}
		return out
	case *apppb.Item_Agent:
		return "agent:" + k.Agent.GetText()
	case *apppb.Item_Reasoning:
		return "think:" + k.Reasoning.GetText()
	case *apppb.Item_ToolCall:
		c := k.ToolCall
		return fmt.Sprintf("call:%s:%s:%s:%s:%s", c.GetCallId(), c.GetTool(), c.GetKind(), c.GetTitle(), c.GetInput())
	case *apppb.Item_ToolResult:
		r := k.ToolResult
		out := fmt.Sprintf("result:%s:%v:%s", r.GetCallId(), r.GetError(), r.GetOutput())
		if r.GetTask() != "" {
			out += "[task " + r.GetTask() + "]"
		}
		for _, im := range r.GetImages() {
			out += fmt.Sprintf("[image %q]", im.GetData())
		}
		return out
	case *apppb.Item_Retry:
		return fmt.Sprintf("retry:%d/%d:%d:%d:%s", k.Retry.GetAttempt(), k.Retry.GetMax(), k.Retry.GetDelayMs(), k.Retry.GetStatus(), k.Retry.GetError())
	case *apppb.Item_Compaction:
		return "compaction:" + k.Compaction.GetSummary()
	case *apppb.Item_Interruption:
		return "interrupted:"
	case *apppb.Item_Notice:
		return fmt.Sprintf("notice:%v:%s", k.Notice.GetError(), k.Notice.GetText())
	case *apppb.Item_Task:
		u := k.Task
		return fmt.Sprintf("task:%s/%s/%s/%s/%s/%s/%d/%d/%d", u.GetTask(), u.GetCall(), u.GetStatus(), u.GetSummary(), u.GetResult(), u.GetEvent(), u.GetTokens(), u.GetToolUses(), u.GetDurationMs())
	case *apppb.Item_Plan:
		var steps []string
		for _, st := range k.Plan.GetSteps() {
			steps = append(steps, fmt.Sprintf("%s=%s/%s", st.GetId(), st.GetText(), strings.TrimPrefix(st.GetStatus().String(), "PLAN_STATUS_")))
		}
		return fmt.Sprintf("plan:%v:%s", k.Plan.GetWhole(), strings.Join(steps, ","))
	case *apppb.Item_Usage:
		u := k.Usage
		return fmt.Sprintf("usage:%d/%d/%d/%d", u.GetInput(), u.GetCacheRead(), u.GetCacheWrite(), u.GetOutput())
	}
	return "?"
}

func render(items []*apppb.Item) string {
	var out []string
	for _, it := range items {
		kind, text, _ := strings.Cut(show(it), ":")
		out = append(out, kind+":"+it.GetId()+":"+text)
	}
	return strings.Join(out, "|")
}

func TestProjectEntries(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{`{"type":"user","uuid":"u1","message":{"role":"user","content":"hello"}}`, "user:u1:hello"},
		{`{"type":"user","uuid":"u2","message":{"content":[{"type":"text","text":"a"},{"type":"image"},{"type":"text","text":"b"}]}}`, "user:u2:a\nb"},
		{`{"type":"user","uuid":"u3","message":{"content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aGk="}},{"type":"text","text":"look"}]}}`,
			`user:u3:look[image "hi"]`},
		// An image Claude Code read for the message that mentioned it.
		{`{"type":"attachment","uuid":"a1","parentUuid":"u5","attachment":{"type":"file","filename":"/x/shot.png","content":{"type":"image","file":{"base64":"aGk=","type":"image/png"}}}}`,
			`user:a1:@/x/shot.png(to u5)[image "hi"]`},
		{`{"type":"user","uuid":"u4","message":{"content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aGk="}}]}}`,
			`user:u4:[image "hi"]`},
		{`{"type":"assistant","uuid":"a1","message":{"content":[{"type":"text","text":"x"}]}}`, "agent:a1:x"},
		{`{"type":"assistant","uuid":"a2","message":{"content":[{"type":"thinking"},{"type":"text","text":"y"},{"type":"tool_use"},{"type":"text","text":"z"}]}}`, "agent:a2/1:y|agent:a2/3:z"},
		{`{"type":"assistant","uuid":"a3","message":{"content":[{"type":"tool_use"}]}}`, ""},
		{`{"type":"assistant","uuid":"a4","message":{"content":[{"type":"thinking","thinking":"hm","signature":"s"},{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"ls -l"}}]}}`,
			`think:a4:hm|call:a4/1:toolu_1:Bash:TOOL_KIND_EXECUTE:ls -l:{"command":"ls -l"}`},
		{`{"type":"assistant","uuid":"a5","message":{"content":[{"type":"tool_use","id":"toolu_2","name":"mcp__x__y","input":{}}]}}`,
			`call:a5:toolu_2:mcp__x__y:TOOL_KIND_UNSPECIFIED:mcp__x__y:{}`},
		{`{"type":"assistant","uuid":"p1","message":{"content":[{"type":"tool_use","id":"toolu_p1","name":"TodoWrite","input":{"todos":[{"content":"Write the tests","status":"completed","activeForm":"Writing"},{"content":"Fix it","status":"in_progress","activeForm":"Fixing"}]}}]}}`,
			"plan:p1:true:=Write the tests/COMPLETED,=Fix it/IN_PROGRESS"},
		{`{"type":"assistant","uuid":"p2","message":{"content":[{"type":"tool_use","id":"toolu_p2","name":"TaskCreate","input":{"subject":"Write the tests","description":"d"}}]}}`, ""},
		{`{"type":"user","uuid":"p3","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_p2","content":"Task #3 created successfully: Write the tests"}]}}`,
			"plan:p3:false:3=Write the tests/PENDING"},
		{`{"type":"assistant","uuid":"p4","message":{"content":[{"type":"tool_use","id":"toolu_p4","name":"TaskUpdate","input":{"taskId":"3","status":"deleted"}}]}}`,
			"plan:p4:false:3=/DELETED"},
		{`{"type":"assistant","uuid":"p5","message":{"content":[{"type":"tool_use","id":"toolu_p5","name":"TaskUpdate","input":{"subject":"no id"}}]}}`,
			`call:p5:toolu_p5:TaskUpdate:TOOL_KIND_UNSPECIFIED:TaskUpdate:{"subject":"no id"}`},
		{`{"type":"user","uuid":"r1","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"out"}]}}`, "result:r1:toolu_1:false:out"},
		{`{"type":"user","uuid":"r2","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","is_error":true,"content":[{"type":"text","text":"a"},{"type":"image"},{"type":"text","text":"b"}]},{"type":"text","text":"note"}]}}`,
			"result:r2:toolu_1:true:a\nb"},
		{`{"type":"user","uuid":"r3","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aGk="}},` +
			`{"type":"image","source":{"type":"base64","data":"not base64"}},{"type":"image","source":{"type":"url","data":"aGk="}},{"type":"text","text":"shot"}]}]}}`,
			`result:r3:toolu_1:false:shot[image "hi"]`},
	} {
		items, err := (&Agent{}).Project([]byte(tc.line))
		if err != nil || render(items) != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.line, render(items), err, tc.want)
		}
	}
}

func TestProjectSkipsEntriesNotShown(t *testing.T) {
	for _, line := range []string{
		`not json`,
		`{"type":"user","uuid":"u","message":{"content":[{"type":"tool_result","content":"out"}]}}`,
		`{"type":"user","uuid":"u","isMeta":true,"message":{"content":"caveat"}}`,
		`{"type":"user","uuid":"u","isSidechain":true,"message":{"content":"sub"}}`,
		`{"type":"user","uuid":"u","message":{"content":"<local-command-stdout></local-command-stdout>"}}`,
		// The compaction's own item stands for the /compact that made it.
		`{"type":"user","uuid":"k","message":{"role":"user","content":"<command-name>/compact</command-name>\n            <command-message>compact</command-message>\n            <command-args></command-args>"}}`,
		`{"type":"user","uuid":"o","message":{"role":"user","content":"<local-command-stdout>Compacted </local-command-stdout>"}}`,
		`{"type":"system","subtype":"local_command","uuid":"s","content":"<local-command-stdout>Compacted (ctrl+o to see full summary)</local-command-stdout>"}`,
		`{"type":"system","uuid":"s","subtype":"local_command","content":"<local-command-stdout></local-command-stdout>","commandRun":{"command":"clear"}}`,
		`{"type":"system","uuid":"s","subtype":"model_refusal_no_fallback","content":"","level":"warning"}`,
		`{"type":"system","uuid":"s","subtype":"informational","content":" ","level":"notice"}`,
		`{"type":"system","uuid":"s","subtype":"compact_boundary","content":"Conversation compacted","compactMetadata":{"trigger":"manual"}}`,
		`{"type":"user","uuid":"u","teamName":"t","message":{"content":"team"}}`,
		`{"type":"summary","summary":"title","leafUuid":"x"}`,
		`{"type":"system","uuid":"s","message":{"content":"x"}}`,
		`{"type":"user","message":{"content":"no uuid"}}`,
		`{"type":"attachment","uuid":"a","parentUuid":"u","attachment":{"type":"file","filename":"/x/a.txt","content":{"type":"text","file":{"content":"text"}}}}`,
		`{"type":"attachment","uuid":"a","parentUuid":"u","attachment":{"type":"environment","content":{"file":null}}}`,
		`{"type":"attachment","uuid":"a","attachment":{"type":"file","filename":"/x/shot.png","content":{"type":"image","file":{"base64":"aGk="}}}}`,
		`{"type":"attachment","uuid":"a","parentUuid":"u","attachment":{"type":"file","filename":"/x/shot.png","content":{"type":"image","file":{"base64":"not base64"}}}}`,
	} {
		if items, err := (&Agent{}).Project([]byte(line)); err == nil || len(items) > 0 {
			t.Errorf("%s: got %q, %v", line, render(items), err)
		}
	}
}

// Entries Claude Code writes itself, in the shapes 2.1.318 writes them.
func TestProjectClaudeCodesOwnEntries(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{`{"type":"user","uuid":"i1","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`, "interrupted:i1:"},
		{`{"type":"user","uuid":"i2","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user for tool use]"}]}}`, "interrupted:i2:"},
		{`{"type":"user","uuid":"c1","isVisibleInTranscriptOnly":true,"isCompactSummary":true,"message":{"role":"user","content":` +
			`"This session is being continued.\n\n<system-reminder>\nx\n</system-reminder>\nSummary:\nThe user said hi.\n\nMore.\n\nIf you need specific details from before compaction, read it.\nContinue."}}`,
			"compaction:c1:The user said hi.\n\nMore."},
		{`{"type":"user","uuid":"c2","isCompactSummary":true,"message":{"content":"Another shape"}}`, "compaction:c2:Another shape"},
		{`{"type":"user","uuid":"k2","message":{"role":"user","content":"<command-name>/model</command-name>\n <command-message>model</command-message>\n <command-args> opus </command-args>"}}`,
			"user:k2:/model opus"},
		{`{"type":"user","uuid":"o2","message":{"role":"user","content":"<local-command-stderr>No such command</local-command-stderr>"}}`, "notice:o2:true:No such command"},
		{`{"type":"system","subtype":"local_command","uuid":"s1","content":"<local-command-stderr>Error during compaction: summarization produced empty response</local-command-stderr>",` +
			`"level":"info","isMeta":false,"commandRun":{"command":"compact","args":""},"commandOutcome":{"kind":"failed"}}`,
			"notice:s1:true:Error during compaction: summarization produced empty response"},
		{`{"type":"system","subtype":"local_command","uuid":"s2","content":"<local-command-stdout>Done</local-command-stdout>","commandOutcome":{"kind":"failed"}}`, "notice:s2:true:Done"},
		{`{"type":"assistant","uuid":"x1","message":{"id":"8e66","model":"<synthetic>","role":"assistant","stop_reason":"stop_sequence",` +
			`"content":[{"type":"text","text":"API Error: Claude's response exceeded the 32000 output token maximum."}]}}`,
			"notice:x1:true:API Error: Claude's response exceeded the 32000 output token maximum."},
		{`{"type":"assistant","uuid":"x2","message":{"id":"8e67","model":"<synthetic>","role":"assistant",` +
			`"content":[{"type":"text","text":"No response requested."}]}}`, ""},
		{`{"type":"system","subtype":"informational","uuid":"y1","content":"claude-mock's safeguards stopped the response above · continuing once with that noted","level":"notice"}`,
			"notice:y1:false:claude-mock's safeguards stopped the response above · continuing once with that noted"},
		{`{"type":"system","subtype":"informational","uuid":"y2","content":"Something went wrong","level":"warning"}`, "notice:y2:true:Something went wrong"},
		// Text that only looks like Claude Code's stays the user's.
		{`{"type":"user","uuid":"u1","message":{"content":"see <command-name>/x</command-name>"}}`, "user:u1:see <command-name>/x</command-name>"},
		{`{"type":"user","uuid":"u2","message":{"content":"[Request interrupted by user] please"}}`, "user:u2:[Request interrupted by user] please"},
		// A background task's news, tied to the call that started it.
		{`{"type":"user","uuid":"t1","origin":{"kind":"task-notification"},"message":{"content":"<task-notification>\n<task-id>a1</task-id>\n<tool-use-id>toolu_9</tool-use-id>\n<output-file>/tmp/x.output</output-file>\n<status>completed</status>\n<summary>Agent \"Review\" finished</summary>\n<note>may notify again</note>\n<result>No <status>failed</status> here</result>\n<usage><subagent_tokens>54277</subagent_tokens><tool_uses>9</tool_uses><duration_ms>39660</duration_ms></usage>\n</task-notification>"}}`,
			`task:t1:a1/toolu_9/TASK_STATUS_COMPLETED/Agent "Review" finished/No <status>failed</status> here//54277/9/39660`},
		{`{"type":"user","uuid":"t2","origin":{"kind":"task-notification"},"message":{"content":"<task-notification><task-id>b2</task-id><status>killed</status><summary>Tests stopped</summary></task-notification>"}}`,
			"task:t2:b2//TASK_STATUS_STOPPED/Tests stopped///0/0/0"},
		{`{"type":"user","uuid":"t3","origin":{"kind":"task-notification"},"message":{"content":"<task-notification><task-id>m3</task-id><summary>Monitor event: \"logs\"</summary><event>== done</event></task-notification>"}}`,
			`task:t3:m3//TASK_STATUS_UNSPECIFIED/Monitor event: "logs"//== done/0/0/0`},
		// What a restart of Claude Code left behind ends each of them, said once.
		{`{"type":"user","uuid":"t4","origin":{"kind":"task-notification"},"message":{"content":"<task-notification>\n<task-id>bx1</task-id>\n<task-id>bx2</task-id>\n<task-id>__orphan_summary__:shell</task-id>\n<status>stopped</status>\n<summary>2 background shell command tasks didn't finish before the previous session ended.</summary>\n</task-notification>"}}`,
			"task:t4:bx1//TASK_STATUS_STOPPED/2 background shell command tasks didn't finish before the previous session ended.///0/0/0|task:t4/task:bx2:bx2//TASK_STATUS_STOPPED////0/0/0"},
		{`{"type":"user","uuid":"u3","message":{"content":"<summary>mine</summary>"}}`, "user:u3:<summary>mine</summary>"},
		// News of a task given in the middle of a turn.
		{`{"type":"attachment","uuid":"q1","parentUuid":"p","attachment":{"type":"queued_command","commandMode":"task-notification","prompt":"<task-notification><task-id>b5</task-id><tool-use-id>toolu_5</tool-use-id><status>completed</status><summary>Build done</summary></task-notification>"}}`,
			"task:q1:b5/toolu_5/TASK_STATUS_COMPLETED/Build done///0/0/0"},
		// What a call started in the background, and its stop.
		{`{"type":"user","uuid":"b1","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_b","content":"Command running in background with ID: bx7. Output is being written to: /tmp/x"}]}}`,
			"result:b1:toolu_b:false:Command running in background with ID: bx7. Output is being written to: /tmp/x[task bx7]"},
		{`{"type":"user","uuid":"b2","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_a","content":[{"type":"text","text":"Async agent launched successfully.\nagentId: a9f (internal ID)"}]}]}}`,
			"result:b2:toolu_a:false:Async agent launched successfully.\nagentId: a9f (internal ID)[task a9f]"},
		// A subagent that ran to its end names its agentId after its report:
		// it started nothing that runs on.
		{`{"type":"user","uuid":"b5","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_f","content":[{"type":"text","text":"All good.\nagentId: a7c (use SendMessage to continue this agent)"}]}]}}`,
			"result:b5:toolu_f:false:All good.\nagentId: a7c (use SendMessage to continue this agent)"},
		{`{"type":"user","uuid":"b3","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_s","content":"{\"message\":\"Successfully stopped task: bx7 (make)\",\"task_id\":\"bx7\"}"}]}}`,
			`result:b3:toolu_s:false:{"message":"Successfully stopped task: bx7 (make)","task_id":"bx7"}|task:b3/stopped:bx7//TASK_STATUS_STOPPED/Successfully stopped task: bx7 (make)///0/0/0`},
		{`{"type":"user","uuid":"b4","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_s","is_error":true,"content":"{\"message\":\"Successfully stopped task: bx7\",\"task_id\":\"bx7\"}"}]}}`,
			`result:b4:toolu_s:true:{"message":"Successfully stopped task: bx7","task_id":"bx7"}`},
	} {
		items, err := (&Agent{}).Project([]byte(tc.line))
		if err != nil || render(items) != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.line, render(items), err, tc.want)
		}
	}
}

func TestProjectStampsTime(t *testing.T) {
	items, err := (&Agent{}).Project([]byte(`{"type":"assistant","uuid":"a","timestamp":"2026-11-07T12:07:11.436Z","message":{"content":[{"type":"text","text":"x"},{"type":"text","text":"y"}]}}`))
	if err != nil || len(items) != 2 || items[0].GetAtMs() != 1794053231436 || items[1].GetAtMs() != 1794053231436 {
		t.Fatalf("got %v, %v", items, err)
	}
	items, err = (&Agent{}).Project([]byte(`{"type":"user","uuid":"u","timestamp":"soon","message":{"content":"hi"}}`))
	if err != nil || len(items) != 1 || items[0].GetAtMs() != 0 {
		t.Fatalf("unreadable time: %v, %v", items, err)
	}
}

func TestProjectBoundsToolInputAndOutput(t *testing.T) {
	big := strings.Repeat("x", maxOutput+10)
	items, err := (&Agent{}).Project([]byte(`{"type":"user","uuid":"r","message":{"content":[{"type":"tool_result","tool_use_id":"t","content":"` + big + `"}]}}`))
	if r := items[0].GetToolResult(); err != nil || len(r.GetOutput()) != maxOutput || !r.GetOutputTruncated() {
		t.Fatalf("result: %d bytes, truncated %v, %v", len(r.GetOutput()), r.GetOutputTruncated(), err)
	}
	items, err = (&Agent{}).Project([]byte(`{"type":"assistant","uuid":"a","message":{"content":[{"type":"tool_use","id":"t","name":"Write","input":{"content":"` + big + `"}}]}}`))
	if c := items[0].GetToolCall(); err != nil || c.GetInput() != "" || !c.GetInputTruncated() || c.GetKind() != apppb.ToolKind_TOOL_KIND_EDIT {
		t.Fatalf("call: %v, %v", c, err)
	}
}

func TestProjectFolder(t *testing.T) {
	if got := projectFolder("/Users/me/src/my.app_x"); got != "-Users-me-src-my-app-x" {
		t.Fatalf("got %q", got)
	}
	if got := projectFolder("/tmp/中文"); got != "-tmp---" {
		t.Fatalf("non-ASCII: %q", got)
	}
	long := projectFolder("/" + strings.Repeat("a", 300))
	if len(long) <= 200 || long[200] != '-' || !strings.HasPrefix(long, "-aaa") {
		t.Fatalf("long: %q", long)
	}
}

func TestProjectCountsEachRequestOnce(t *testing.T) {
	usage := `"usage":{"input_tokens":10,"cache_read_input_tokens":200,"cache_creation_input_tokens":30,"output_tokens":4}`
	for _, tc := range []struct{ line, want string }{
		{`{"type":"assistant","uuid":"a1","message":{"id":"msg_1","model":"claude-x","content":[{"type":"text","text":"x"}],` + usage + `}}`,
			"agent:a1:x|usage:usage:msg_1:10/200/30/4"},
		// Another block of the same message names the same request.
		{`{"type":"assistant","uuid":"a2","message":{"id":"msg_1","model":"claude-x","content":[{"type":"thinking"}],` + usage + `}}`,
			"usage:usage:msg_1:10/200/30/4"},
		// A subagent's requests are its own.
		{`{"type":"assistant","uuid":"a3","isSidechain":true,"message":{"id":"msg_2","model":"claude-x","content":[{"type":"text","text":"x"}],` + usage + `}}`, ""},
		{`{"type":"assistant","uuid":"a4","message":{"id":"msg_3","model":"<synthetic>","content":[{"type":"text","text":"x"}],` + usage + `}}`, "notice:a4:true:x"},
	} {
		items, err := (&Agent{}).Project([]byte(tc.line))
		if got := render(items); got != tc.want || err != nil && tc.want != "" {
			t.Errorf("%s: got %q, %v; want %q", tc.line, got, err, tc.want)
		}
	}
}

// Other things Claude Code gives the model in the middle of a turn, such as
// a prompt queued as the user typed it, are not news of a task.
func TestQueuedPromptsAreNotTasks(t *testing.T) {
	// Typed by the user while a turn ran: their words, however they read.
	typed := `{"type":"attachment","uuid":"q2","parentUuid":"p","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"<task-notification><task-id>b6</task-id><status>completed</status><summary>Typed</summary></task-notification>"}}`
	items, err := (&Agent{}).Project([]byte(typed))
	if err != nil || len(items) != 1 || !items[0].GetUser().GetSteer() || items[0].GetUser().GetText() == "" {
		t.Errorf("typed: got %q, %v", render(items), err)
	}
	notice := `{"type":"attachment","uuid":"q3","parentUuid":"p","attachment":{"type":"queued_command","commandMode":"task-notification","prompt":[{"type":"text","text":"x"}]}}`
	if items, err := (&Agent{}).Project([]byte(notice)); !errors.Is(err, errSkipped) {
		t.Errorf("notice: got %q, %v", render(items), err)
	}
}

// A command's news says what it exited with at its end, whatever its
// command says.
func TestExitCodeOfACommandsNews(t *testing.T) {
	for summary, want := range map[string]int32{
		`Background command "make" completed (exit code 0)`:                     0,
		`Background command "make" failed with exit code 144`:                   144,
		`Background command "echo (exit code 9)" completed (exit code 1: none)`: 1,
		`Agent "make" finished (exit code 3)`:                                   -1,
		`Background command "make" was stopped`:                                 -1,
	} {
		got := exitCode(summary)
		if want < 0 && got != nil || want >= 0 && (got == nil || *got != want) {
			t.Errorf("%s: got %v", summary, got)
		}
	}
}
