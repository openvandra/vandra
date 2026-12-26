package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

// Shapes as Codex 0.163.0 sends and writes them, with synthetic content.
const (
	liveSpawn = `{"type":"collabAgentToolCall","id":"call_s","tool":"spawnAgent","status":"completed","senderThreadId":"parent",` +
		`"receiverThreadIds":["child"],"prompt":"Look around\nthen report","model":"m","reasoningEffort":"medium",` +
		`"agentsStates":{"child":{"status":"pendingInit","message":null}}}`
	rolloutSpawn = `{"type":"CollabAgentToolCall","id":"call_s","tool":"spawn_agent","status":"completed","sender_thread_id":"parent",` +
		`"receiver_thread_ids":["child"],"receiver_agents":[{"thread_id":"child","agent_nickname":"Ada","agent_role":"explorer"}],` +
		`"prompt":"Look around\nthen report","model":"m","reasoning_effort":"medium","agents_states":{"child":"pending_init"}}`
	liveWait = `{"type":"collabAgentToolCall","id":"call_w","tool":"wait","status":"completed","senderThreadId":"parent",` +
		`"receiverThreadIds":["child"],"prompt":null,"model":null,"reasoningEffort":null,` +
		`"agentsStates":{"child":{"status":"completed","message":"Found two files."}}}`
	rolloutWait = `{"type":"CollabAgentToolCall","id":"call_w","tool":"wait","status":"completed","sender_thread_id":"parent",` +
		`"receiver_thread_ids":["child"],"receiver_agents":[{"thread_id":"child","agent_nickname":"Ada","agent_role":"explorer"}],` +
		`"agents_states":{"child":{"completed":"Found two files."}}}`
)

// liveActivity and rolloutActivity are a subagent's activity, as Codex's
// newer multi-agent tools record it, with synthetic content.
func liveActivity(id, kind string) string {
	return `{"type":"subAgentActivity","id":"` + id + `","kind":"` + kind + `","agentThreadId":"kid","agentPath":"/root/roots_reviewer","model":null}`
}

func rolloutActivity(id, kind string) string {
	return `{"type":"SubAgentActivity","model":null,"reasoning_effort":null,"id":"` + id + `","kind":"` + kind +
		`","agent_thread_id":"kid","agent_path":"/root/roots_reviewer"}`
}

// A subagent runs on after the call that spawned it returns, until a call
// sees it end, by any end Codex gives, or until news of its end; a call
// that sees it still running ends nothing.
func TestSubagentsEndWhenSeenToEnd(t *testing.T) {
	for state, want := range map[string]string{
		`{"status":"errored","message":"boom"}`: "task:child:FAILED",
		`{"status":"shutdown","message":null}`:  "task:child:STOPPED",
		`{"status":"notFound","message":null}`:  "task:child:STOPPED",
		`{"status":"running","message":null}`:   "",
	} {
		var it liveItem
		raw := strings.Replace(liveWait, `{"status":"completed","message":"Found two files."}`, state, 1)
		if err := json.Unmarshal([]byte(raw), &it); err != nil {
			t.Fatal(err)
		}
		items := it.items()
		got := ""
		if last := items[len(items)-1]; last.GetTask() != nil {
			got = show(last)
		}
		if got != want {
			t.Errorf("wait seeing %s: %q, want %q", state, got, want)
		}
	}
	var failed liveItem
	_ = json.Unmarshal([]byte(strings.Replace(liveSpawn, `"status":"completed"`, `"status":"failed"`, 1)), &failed)
	if items := failed.items(); items[1].GetToolResult().GetTask() != "" {
		t.Errorf("a failed spawn left a subagent running: %s", render(items))
	}
}

func TestSubagentCallsShowLiveAsInTheRollout(t *testing.T) {
	for _, tc := range []struct{ live, rollout, want string }{
		{liveSpawn, rolloutSpawn, `call_s=call:call_s:spawn_agent:TOOL_KIND_DELEGATE:Look around:{"prompt":"Look around\nthen report"}|call_s/result=result:call_s:false:[task child]`},
		{liveWait, rolloutWait, `call_w=call:call_w:wait_agent:TOOL_KIND_UNSPECIFIED::|call_w/result=result:call_w:false:completed: Found two files.|call_w/ended/child=task:child:COMPLETED`},
		{liveActivity("call_a", "started"), rolloutActivity("call_a", "started"), `call_a=call:call_a:spawn_agent:TOOL_KIND_DELEGATE:roots reviewer:|call_a/result=result:call_a:false:[task kid]`},
		{liveActivity("done_a", "completed"), rolloutActivity("done_a", "completed"), `done_a=task:kid:COMPLETED`},
		{liveActivity("int_a", "interrupted"), rolloutActivity("int_a", "interrupted"), `int_a=task:kid:STOPPED`},
		{liveActivity("msg_a", "interacted"), rolloutActivity("msg_a", "interacted"), ``},
	} {
		var it liveItem
		if err := json.Unmarshal([]byte(tc.live), &it); err != nil {
			t.Fatal(err)
		}
		fromRollout, err := (&Agent{}).Project([]byte(completedLine(tc.rollout)))
		// A record of nothing to show is skipped.
		if got := render(it.items()); (err != nil) != (tc.want == "") || got != tc.want || render(fromRollout) != tc.want {
			t.Errorf("live %q, rollout %q (%v), want %q", got, render(fromRollout), err, tc.want)
		}
	}
	var started liveItem
	_ = json.Unmarshal([]byte(strings.Replace(liveSpawn, `"completed"`, `"inProgress"`, 1)), &started)
	if items := started.items(); len(items) != 1 {
		t.Errorf("a spawn under way has a result: %s", render(items))
	}
}

// threadRollout writes thread's rollout under home, of the items given.
func threadRollout(t *testing.T, home, thread string, items ...string) {
	t.Helper()
	dir := filepath.Join(home, "sessions", "2026", "01", "02")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	meta, err := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"id": thread}})
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{string(meta)}
	for _, it := range items {
		lines = append(lines, completedLine(it))
	}
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-01-02T03-04-05-"+thread+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSubagentIsReadFromTheThreadItsCallSpawned(t *testing.T) {
	home := t.TempDir()
	threadRollout(t, home, "parent", rolloutUser, rolloutSpawn, rolloutWait)
	threadRollout(t, home, "child", `{"type":"UserMessage","id":"cu","content":[{"type":"text","text":"Look around"}]}`, rolloutCmd,
		`{"type":"AgentMessage","id":"cm","content":[{"type":"Text","text":"Found two files."}]}`)
	// A Node that has not read the parent's rollout yet finds the call in it.
	a := &Agent{Home: home}
	s := app.SessionRef{ID: "s", Native: "parent"}
	items, ok, err := a.Subagent(context.Background(), s, "call_s")
	if err != nil || !ok {
		t.Fatalf("ok %v, %v", ok, err)
	}
	got := render(items)
	if !strings.HasPrefix(got, "cu=user:Look around|") || !strings.HasSuffix(got, "|cm=agent:Found two files.") {
		t.Fatalf("subagent items %s", got)
	}
	for _, call := range []string{"call_w", "call_none"} {
		if _, ok, err := a.Subagent(context.Background(), s, call); ok || err != nil {
			t.Errorf("%s: ok %v, %v", call, ok, err)
		}
	}

	// The newer tools name it in the activity of its start.
	threadRollout(t, home, "parent2", rolloutUser, rolloutActivity("call_a", "started"))
	threadRollout(t, home, "kid", `{"type":"AgentMessage","id":"km","content":[{"type":"Text","text":"Roots checked."}]}`)
	items, ok, err = (&Agent{Home: home}).Subagent(context.Background(), app.SessionRef{ID: "s2", Native: "parent2"}, "call_a")
	if err != nil || !ok || render(items) != "km=agent:Roots checked." {
		t.Fatalf("activity's subagent %s, ok %v, %v", render(items), ok, err)
	}
}

func TestSubagentModelComesFromItsOwnTurnContext(t *testing.T) {
	home := t.TempDir()
	threadRollout(t, home, "parent", rolloutSpawn)
	threadRollout(t, home, "child")
	path := (&Agent{Home: home}).TranscriptPath(app.SessionRef{Native: "child"})
	childMeta, err := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"id": "child"}})
	if err != nil {
		t.Fatal(err)
	}
	data := string(childMeta) + "\n" +
		`{"type":"turn_context","payload":{"model":"gpt-child"}}` + "\n" +
		`{"type":"response_item","payload":{"model":"wrong"}}` + "\n" +
		`{"type":"turn_context","payload":{"model":"gpt-child-latest"}}` + "\n" +
		`{"type":"turn_context","payload":{"model":"` + strings.Repeat("x", 257) + `"}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{Home: home}
	s := app.SessionRef{ID: "s", Native: "parent"}
	if got, err := a.SubagentModel(t.Context(), s, "call_s"); err != nil || got != "gpt-child-latest" {
		t.Fatalf("model %q: %v", got, err)
	}
	if got, err := a.SubagentModel(t.Context(), s, "missing"); err != nil || got != "" {
		t.Fatalf("missing %q: %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := a.SubagentModel(ctx, s, "call_s"); err == nil {
		t.Fatal("ignored cancellation")
	}
}
