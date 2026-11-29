package codex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func render(items []*apppb.Item) string {
	var out []string
	for _, it := range items {
		out = append(out, it.GetId()+"="+show(it))
	}
	return strings.Join(out, "|")
}

func completedLine(item string) string {
	return `{"timestamp":"t","ordinal":8,"type":"event_msg","payload":{"type":"item_completed","thread_id":"th","turn_id":"tu","item":` + item + `}}`
}

// Shapes as Codex 0.163.0 writes them, with synthetic content.
var (
	rolloutUser   = `{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"list files","text_elements":[]},{"type":"image","url":"x"}]}`
	rolloutAgent  = `{"type":"AgentMessage","id":"msg_1","content":[{"type":"Text","text":"Two "},{"type":"Text","text":"files."}]}`
	rolloutReason = `{"type":"Reasoning","id":"rs_1","summary_text":["First","Second"],"raw_content":[]}`
	rolloutPatch  = `{"type":"FileChange","id":"call_2","changes":{"/w/b.txt":{"type":"update","unified_diff":"@@ -1 +1 @@\n-hi\n+hello\n","move_path":"/w/c.txt"},` +
		`"/w/a.txt":{"type":"add","content":"new\n"},"/w/old.txt":{"type":"delete","content":"gone\n"}},"status":"completed","stdout":"Success.\n","stderr":""}`
	rolloutMCP = `{"type":"McpToolCall","id":"call_3","server":"echo","tool":"say","arguments":{"text":"hello","n":1},"readOnlyHint":true,` +
		`"status":"completed","result":{"content":[{"type":"text","text":"echo: hello"},{"type":"image","data":"x"},{"type":"image","data":"aGk=","mimeType":"image/png"}]},"duration":{"secs":0,"nanos":1}}`
	rolloutMCPFailed = `{"type":"McpToolCall","id":"call_4","server":"echo","tool":"say","arguments":{},"status":"failed","error":{"message":"server gone"}}`
	rolloutSearch    = `{"type":"WebSearch","id":"ws_1","query":"vandra agents","action":{"type":"search","query":"vandra agents"}}`
	rolloutCmd       = `{"type":"CommandExecution","id":"call_1","process_id":"1","command":["/bin/bash","-lc","ls"],"cwd":"file:///w",` +
		`"parsed_cmd":[{"type":"list_files","cmd":"ls"}],"source":"unified_exec_startup","status":"failed","aggregated_output":"denied\n","exit_code":1}`
)

func TestProjectRolloutItems(t *testing.T) {
	for _, tc := range []struct{ item, want string }{
		{rolloutUser, "u1=user:list files"},
		{rolloutAgent, "msg_1=agent:Two files."},
		{rolloutReason, "rs_1=think:First\n\nSecond"},
		{rolloutCmd, `call_1=call:call_1:shell:TOOL_KIND_SEARCH:ls:{"command":"ls"}|call_1/result=result:call_1:true:denied` + "\n"},
		{rolloutPatch, `call_2=call:call_2:apply_patch:TOOL_KIND_EDIT:/w/a.txt, /w/b.txt, /w/old.txt:` +
			`[FILE_CHANGE_KIND_ADD /w/a.txt "new\n"  false][FILE_CHANGE_KIND_UPDATE /w/b.txt "@@ -1 +1 @@\n-hi\n+hello\n" /w/c.txt false]` +
			`[FILE_CHANGE_KIND_DELETE /w/old.txt "gone\n"  false]|call_2/result=result:call_2:false:`},
		{rolloutMCP, `call_3=call:call_3:mcp__echo__say:TOOL_KIND_UNSPECIFIED:echo: say:{"n":1,"text":"hello"}|call_3/result=result:call_3:false:echo: hello[image "hi"]`},
		{rolloutMCPFailed, `call_4=call:call_4:mcp__echo__say:TOOL_KIND_UNSPECIFIED:echo: say:{}|call_4/result=result:call_4:true:server gone`},
		{rolloutSearch, `ws_1=call:ws_1:web_search:TOOL_KIND_FETCH:vandra agents:{"query":"vandra agents"}|ws_1/result=result:ws_1:false:`},
		{`{"type":"ContextCompaction","id":"c1"}`, "c1=compaction:"},
	} {
		items, err := (&Agent{}).Project([]byte(completedLine(tc.item)))
		if err != nil || render(items) != tc.want {
			t.Errorf("%s:\n got %q, %v\nwant %q", tc.item, render(items), err, tc.want)
		}
	}
}

func TestProjectSkipsRecordsNotShown(t *testing.T) {
	for _, line := range []string{
		`not json`,
		`{"type":"session_meta","payload":{"id":"th","cwd":"/w"}}`,
		`{"type":"response_item","payload":{"type":"message","id":"msg_x","role":"user","content":[{"type":"input_text","text":"<environment_context>…"}]}}`,
		`{"type":"response_item","payload":{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"dup"}]}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{}}}`,
		`{"type":"event_msg","payload":{"type":"turn_aborted","turn_id":"tu","reason":"replaced"}}`,
		`{"type":"event_msg","payload":{"type":"turn_aborted","reason":"interrupted"}}`,
		`{"type":"compacted","payload":{"message":"summary","replacement_history":[]}}`,
		completedLine(`{"type":"Reasoning","id":"rs_2","summary_text":[],"raw_content":[]}`),
		completedLine(`{"type":"AgentMessage","content":[{"type":"Text","text":"no id"}]}`),
	} {
		if items, err := (&Agent{}).Project([]byte(line)); err == nil || len(items) > 0 {
			t.Errorf("%s: got %q, %v", line, render(items), err)
		}
	}
}

// A completed item must map the same from app-server while the turn runs
// as from the rollout afterwards, so that clients see the transcript's copy
// replace the live one rather than a second item.
func TestLiveAndRolloutItemsAgree(t *testing.T) {
	for _, tc := range []struct{ live, rollout string }{
		{`{"type":"userMessage","id":"u1","clientId":null,"content":[{"type":"text","text":"list files","text_elements":[]}]}`, rolloutUser},
		{`{"type":"agentMessage","id":"msg_1","text":"Two files.","phase":null}`, rolloutAgent},
		{`{"type":"reasoning","id":"rs_1","summary":["First","Second"],"content":[]}`, rolloutReason},
		{`{"type":"commandExecution","id":"call_1","command":"/bin/bash -lc 'ls'","cwd":"/w","status":"failed",` +
			`"commandActions":[{"type":"listFiles","command":"ls"}],"aggregatedOutput":"denied\n","exitCode":1}`, rolloutCmd},
		{`{"type":"fileChange","id":"call_2","changes":[{"path":"/w/old.txt","kind":{"type":"delete"},"diff":"gone\n"},` +
			`{"path":"/w/b.txt","kind":{"type":"update","move_path":"/w/c.txt"},"diff":"@@ -1 +1 @@\n-hi\n+hello\n"},` +
			`{"path":"/w/a.txt","kind":{"type":"add"},"diff":"new\n"}],"status":"completed"}`, rolloutPatch},
		{`{"type":"mcpToolCall","id":"call_3","server":"echo","tool":"say","status":"completed","arguments":{"text":"hello","n":1},"appContext":null,` +
			`"readOnlyHint":true,"result":{"content":[{"type":"text","text":"echo: hello"},{"type":"image","data":"x"},{"type":"image","data":"aGk=","mimeType":"image/png"}],"structuredContent":null,"_meta":null},` +
			`"error":null,"durationMs":0}`, rolloutMCP},
		{`{"type":"mcpToolCall","id":"call_4","server":"echo","tool":"say","status":"failed","arguments":{},"result":null,"error":{"message":"server gone"}}`, rolloutMCPFailed},
		{`{"type":"dynamicToolCall","id":"d1","namespace":"vandra","tool":"echo","arguments":{"text":"hi","n":1},"status":"completed","contentItems":[{"type":"inputText","text":"echo: hi"},{"type":"inputImage","imageUrl":"x"},{"type":"inputText","text":"again"}],"success":true,"durationMs":1}`,
			`{"type":"DynamicToolCall","id":"d1","namespace":"vandra","tool":"echo","arguments":{"n":1,"text":"hi"},"status":"completed","content_items":[{"type":"inputText","text":"echo: hi"},{"type":"inputImage","imageUrl":"x"},{"type":"inputText","text":"again"}],"success":true,"duration":{"secs":0,"nanos":1}}`},
		{`{"type":"dynamicToolCall","id":"d2","namespace":"vandra","tool":"echo","arguments":{},"status":"failed","contentItems":null,"success":false}`,
			`{"type":"DynamicToolCall","id":"d2","namespace":"vandra","tool":"echo","arguments":{},"status":"failed","content_items":null,"success":false,"error":"must not appear"}`},
		{`{"type":"webSearch","id":"ws_1","query":"vandra agents","action":{"type":"search","query":"vandra agents","queries":null},"results":null}`, rolloutSearch},
		{`{"type":"contextCompaction","id":"c1"}`, `{"type":"ContextCompaction","id":"c1"}`},
	} {
		var it liveItem
		if err := json.Unmarshal([]byte(tc.live), &it); err != nil {
			t.Fatal(err)
		}
		it.completed = true
		fromRollout, err := (&Agent{}).Project([]byte(completedLine(tc.rollout)))
		if got, want := render(it.items()), render(fromRollout); err != nil || got != want {
			t.Errorf("live %q, rollout %q, %v", got, want, err)
		}
	}
}

// Items still running have no result yet.
func TestStartedToolsHaveNoResult(t *testing.T) {
	for _, live := range []string{
		`{"type":"dynamicToolCall","id":"d","namespace":"vandra","tool":"echo","arguments":{},"status":"inProgress","contentItems":null,"success":null}`,
		`{"type":"fileChange","id":"p","changes":[{"path":"/w/a.txt","kind":{"type":"add"},"diff":"x"}],"status":"inProgress"}`,
		`{"type":"mcpToolCall","id":"m","server":"s","tool":"t","status":"inProgress","arguments":{}}`,
		`{"type":"webSearch","id":"w","query":"","action":null}`,
	} {
		var it liveItem
		if err := json.Unmarshal([]byte(live), &it); err != nil {
			t.Fatal(err)
		}
		if items := it.items(); len(items) != 1 || items[0].GetToolCall() == nil {
			t.Errorf("%s: %s", live, render(items))
		}
	}
}

func TestProjectInterruptedTurn(t *testing.T) {
	line := `{"timestamp":"t","ordinal":23,"type":"event_msg","payload":{"type":"turn_aborted","root_turn_id":"tu","turn_id":"tu","reason":"interrupted",` +
		`"started_at":1,"completed_at":2,"duration_ms":2006}}`
	items, err := (&Agent{}).Project([]byte(line))
	if got := render(items); err != nil || got != "tu/interrupted=interrupted:" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestProjectBoundsDiffs(t *testing.T) {
	big := strings.Repeat("x", maxDiffs-10)
	item := `{"type":"FileChange","id":"p","changes":{"/w/a":{"type":"add","content":"` + big + `"},"/w/b":{"type":"add","content":"0123456789abc"}},"status":"completed"}`
	items, err := (&Agent{}).Project([]byte(completedLine(item)))
	if err != nil {
		t.Fatal(err)
	}
	c := items[0].GetToolCall().GetChanges()
	if len(c) != 2 || c[0].GetDiffTruncated() || c[1].GetDiff() != "0123456789" || !c[1].GetDiffTruncated() {
		t.Fatalf("changes %v", c)
	}
}

func TestProjectBoundsOutput(t *testing.T) {
	big := strings.Repeat("x", maxOutput+5)
	item := `{"type":"CommandExecution","id":"c","command":["cat"],"parsed_cmd":[],"status":"completed","aggregated_output":"` + big + `"}`
	items, err := (&Agent{}).Project([]byte(completedLine(item)))
	if r := items[1].GetToolResult(); err != nil || len(r.GetOutput()) != maxOutput || !r.GetOutputTruncated() {
		t.Fatalf("result: %d bytes, truncated %v, %v", len(r.GetOutput()), r.GetOutputTruncated(), err)
	}
}

func TestVersion(t *testing.T) {
	for ua, want := range map[string]bool{
		"vandra/0.163.0 (Debian 12; aarch64) unknown": true,
		"vandra/1.0.0":   true,
		"vandra/0.162.9": false,
		"vandra/0.163":   false,
		"vandra":         false,
	} {
		v, ok := version(ua)
		if got := ok && !less(v, minVersion); got != want {
			t.Errorf("%q: %v", ua, got)
		}
	}
}

func TestProjectRolloutStampsTime(t *testing.T) {
	line := strings.Replace(completedLine(rolloutAgent), `"timestamp":"t"`, `"timestamp":"2026-11-07T12:07:11.436Z"`, 1)
	items, err := (&Agent{}).Project([]byte(line))
	if err != nil || len(items) != 1 || items[0].GetAtMs() != 1794053231436 {
		t.Fatalf("got %v, %v", items, err)
	}
	items, err = (&Agent{}).Project([]byte(completedLine(rolloutAgent)))
	if err != nil || len(items) != 1 || items[0].GetAtMs() != 0 {
		t.Fatalf("unreadable time: %v, %v", items, err)
	}
}

func TestRolloutCountsEachRequest(t *testing.T) {
	line := `{"timestamp":"2026-01-01T00:00:00Z","type":"token_usage_record","payload":{"response_id":"resp_1","usage":{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":50}}}`
	items, err := (&Agent{}).Project([]byte(line))
	if err != nil || len(items) != 1 || items[0].GetId() != "usage:resp_1" || show(items[0]) != "usage:400/600/0/50" {
		t.Fatalf("items %v, %v", items, err)
	}
}

// The plan is streamed under the turn and kept as the tool's call; both
// give the same steps.
func TestPlanFromBothSources(t *testing.T) {
	const want = "plan:true:Write the tests/IN_PROGRESS,Fix the parser/PENDING"
	line := `{"timestamp":"2026-11-08T08:11:18.300Z","type":"response_item","payload":{"type":"function_call","name":"update_plan",` +
		`"arguments":"{\"explanation\":\"Two steps\",\"plan\":[{\"status\":\"in_progress\",\"step\":\"Write the tests\"},{\"status\":\"pending\",\"step\":\"Fix the parser\"}]}","call_id":"call_1"}}`
	items, err := (&Agent{}).Project([]byte(line))
	if err != nil || len(items) != 1 || items[0].GetId() != "plan:call_1" || show(items[0]) != want {
		t.Fatalf("rollout plan %v, %v", items, err)
	}
	var live struct {
		Plan []planStep `json:"plan"`
	}
	_ = json.Unmarshal([]byte(`{"turnId":"t1","explanation":null,"plan":[{"step":"Write the tests","status":"inProgress"},{"step":"Fix the parser","status":"pending"}]}`), &live)
	if got := show(planItem(livePlanID("t1"), live.Plan)); got != want {
		t.Fatalf("live plan %s", got)
	}
	// Other calls and bad arguments show nothing.
	for _, l := range []string{
		`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{}","call_id":"c"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"update_plan","arguments":"nope","call_id":"c"}}`,
	} {
		if items, _ := (&Agent{}).Project([]byte(l)); len(items) != 0 {
			t.Errorf("%s gave %v", l, items)
		}
	}
}
