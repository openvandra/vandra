package app

import (
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func showProcess(f *fixture, id string) {
	f.t.Helper()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, processesName, id, &apppb.AgentProcess{Processes: 1})
	}); err != nil {
		f.t.Fatal(err)
	}
}

func TestTokenProcessesAcrossNodes(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	showProcess(one, sidA)
	showProcess(two, sidA)
	showProcess(two, sidB)
	read, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	code, out := two.api(loopback, read, "process.list", "{}")
	rows, _ := out["processes"].([]any)
	if code != 200 || len(rows) != 3 {
		t.Fatalf("network: %d %v", code, out)
	}
	message, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope())
	target := one.app.sessionURI(sidA)
	control, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: target}})
	code, out = two.api(loopback, control, "process.list", "{}")
	rows, _ = out["processes"].([]any)
	if code != 200 || len(rows) != 1 || rows[0].(map[string]any)["uri"] != target {
		t.Fatalf("scoped: %d %v", code, out)
	}
	for _, method := range []string{"process.start", "process.stop"} {
		for _, tc := range []struct{ token, uri, want string }{
			{read, target, "forbidden"},
			{message, target, "forbidden"},
			{control, two.app.sessionURI(sidA), "forbidden"},
			{control, one.app.sessionURI(sidB), "forbidden"},
			// Only the target Node can refuse its agent's missing capability.
			{control, target, "unavailable"},
		} {
			if code, out := two.api(loopback, tc.token, method, `{"session":"`+tc.uri+`"}`); out["code"] != tc.want {
				t.Fatalf("%s %s: %d %v, want %s", method, tc.uri, code, out, tc.want)
			}
		}
	}
}

func TestTokenStopProtectsWork(t *testing.T) {
	for _, tc := range []struct{ prompt, want string }{
		{"hello", "running"}, {"queue", "queued"}, {"ask", "pending"}, {"question", "pending"},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			f, calls := stopFixture(t)
			create(f)
			token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
			f.must("session.send", send(tc.prompt))
			f.started(tc.prompt)
			if tc.want == "pending" {
				f.pending()
			}
			if tc.want == "queued" {
				f.must("session.send", send("later"))
			}
			showProcess(f, sid)
			code, out := f.api(loopback, token, "process.list", "{}")
			rows, _ := out["processes"].([]any)
			if code != 200 || len(rows) != 1 {
				t.Fatalf("list: %d %v", code, out)
			}
			row := rows[0].(map[string]any)
			if row["queued"] != (tc.want == "queued") || row["pending"] != (tc.want == "pending") {
				t.Fatalf("flags: %v", row)
			}
			body := `{"session":"` + sid + `"}`
			if _, out := f.api(loopback, token, "process.stop", body); out["code"] != tc.want {
				t.Fatalf("stop: %v", out)
			}
			if f.session(sid).GetState() != apppb.SessionState_SESSION_STATE_RUNNING {
				t.Fatal("refusal cancelled the turn")
			}
			code, out = f.api(loopback, token, "process.stop", `{"session":"`+sid+`","force":true}`)
			if tc.want != "running" {
				if out["code"] != tc.want {
					t.Fatalf("force: %d %v", code, out)
				}
				if tc.want == "queued" {
					f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
					f.waitIdle(sid)
					if _, out := f.api(loopback, token, "process.stop", body); out["code"] != "queued" || queueOf(f.queue(sid)) != "later" {
						t.Fatalf("idle queue: %v", out)
					}
				}
				return
			}
			if code != 200 {
				t.Fatalf("force: %d %v", code, out)
			}
			f.called(calls, "stop:n1")
			f.waitIdle(sid)
			if f.lastTurn(sid) != "TURN_STATUS_CANCELLED" {
				t.Fatal("turn was not cancelled")
			}
			if code, out := f.api(loopback, token, "process.start", body); code != 200 {
				t.Fatalf("start: %d %v", code, out)
			}
			f.called(calls, "start:n1+tools")
		})
	}
}

func TestMCPProcessStopKeepsConversationForNextTurn(t *testing.T) {
	f, calls := stopFixture(t)
	create(f)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	w := f.mcp(loopback, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"process_stop","arguments":{"session":"`+sid+`"}}}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), `"isError":true`) {
		t.Fatalf("stop: %s", w.Body)
	}
	f.called(calls, "stop:n1")
	equal(t, f.items(sid), "user:hello", "agent:hi")
	f.must("session.send", send("next"))
	f.started("next")
	f.agent.release <- nil
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:hello", "agent:hi", "user:next", "agent:hi")
}

func TestMergeProcessesBoundsResultsAndNamesMissingNodes(t *testing.T) {
	limit := state.DefaultLimits().MaxQueryResult
	row := &apppb.ListedProcess{Title: strings.Repeat("x", limit/2)}
	answer, err := proto.Marshal(&apppb.ListedProcesses{Processes: []*apppb.ListedProcess{row}})
	if err != nil {
		t.Fatal(err)
	}
	got := mergeProcesses([][]byte{answer, answer}, []string{"missing"})
	if len(got.GetProcesses()) != 1 || !got.GetPartial() || proto.Size(got) > limit || strings.Join(got.GetUnreachable(), ",") != "missing" {
		t.Fatalf("rows %d, partial %v, bytes %d, unreachable %v", len(got.GetProcesses()), got.GetPartial(), proto.Size(got), got.GetUnreachable())
	}
}

func TestTokenStopProtectsIdleWork(t *testing.T) {
	for _, flag := range []string{"background", "subagents", "retry"} {
		t.Run(flag, func(t *testing.T) {
			f, calls := stopFixture(t)
			create(f)
			token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
			f.eventually("initial background scan", func() bool { return f.app.tasked.Load() != nil })
			showProcess(f, sid)
			if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
				s, err := loadSession(tx, sid)
				if err != nil {
					return err
				}
				s.Subagents = []*apppb.Subagent{{State: apppb.SubagentState_SUBAGENT_STATE_DONE}}
				switch flag {
				case "background":
					s.Background = []*apppb.BackgroundTask{{Task: "monitor"}}
				case "subagents":
					s.Subagents[0].State = apppb.SubagentState_SUBAGENT_STATE_RUNNING
				case "retry":
					s.Retry = &apppb.Retry{AtMs: time.Now().Add(time.Hour).UnixMilli()}
				}
				return saveSession(tx, s)
			}); err != nil {
				t.Fatal(err)
			}
			code, out := f.api(loopback, token, "process.list", "{}")
			rows, _ := out["processes"].([]any)
			if code != 200 || len(rows) != 1 {
				t.Fatalf("list: %d %v", code, out)
			}
			row := rows[0].(map[string]any)
			for _, key := range []string{"background", "subagents", "retry"} {
				if row[key] != (key == flag) {
					t.Fatalf("flags: %v", row)
				}
			}
			want := "background"
			if flag == "retry" {
				want = "retry"
			}
			if _, out := f.api(loopback, token, "process.stop", `{"session":"`+sid+`"}`); out["code"] != want {
				t.Fatalf("stop: %v", out)
			}
			code, out = f.api(loopback, token, "process.stop", `{"session":"`+sid+`","force":true}`)
			if flag == "retry" {
				if out["code"] != "retry" || f.session(sid).GetRetry() == nil {
					t.Fatalf("forced stop lost the retry: %v", out)
				}
				return
			}
			if code != 200 {
				t.Fatalf("force: %d %v", code, out)
			}
			f.called(calls, "stop:")
		})
	}
}
