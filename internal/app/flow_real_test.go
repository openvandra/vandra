//go:build bridgereal

package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/app/pi"
	"github.com/openvandra/vandra/internal/apppb"
)

// The prompts never repeat a previous reply. Check the actual input to
// the next model call, including across a restart during an approval.
func TestRealFlowContinuesAfterApprovalOnRestart(t *testing.T) {
	const id = "sessionaaaaaaaaaaaaaaaaaaa"
	model := fakemodel.NewResponses(t, func(r fakemodel.ResponsesRequest) fakemodel.ResponsesReply {
		var reply json.RawMessage
		switch r.LastUserText() {
		case "Plan":
			reply = fakemodel.OutputText("Plan result")
		case "Apply":
			if !bytes.Contains(r.Body, []byte("Plan result")) {
				t.Error("second step lost the plan")
			}
			if len(r.FunctionOutputs()) == 0 {
				reply = fakemodel.FunctionCall("call_sample", "bash", map[string]string{"command": "echo sample"})
			} else {
				reply = fakemodel.OutputText("Implementation result")
			}
		case "Review\n\nCheck the imports first.":
			if !bytes.Contains(r.Body, []byte("Implementation result")) {
				t.Error("review lost the implementation result")
			}
			reply = fakemodel.OutputText("Review result")
		default:
			t.Errorf("unexpected user input %q", r.LastUserText())
			reply = fakemodel.OutputText("Unexpected input")
		}
		return fakemodel.ResponsesReply{Items: []json.RawMessage{reply}}
	})
	home := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", home)
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("PI_TELEMETRY", "0")
	t.Setenv("PI_SKIP_VERSION_CHECK", "1")
	config := fmt.Sprintf(`{"providers":{"demo":{"api":"openai-responses","baseUrl":%q,"apiKey":"none","models":[{"id":"example","name":"Example"}]}}}`, model.URL()+"/v1")
	if err := os.WriteFile(filepath.Join(home, "models.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	holds, bin := t.TempDir(), buildVandra(t)
	offered := func() app.Offered {
		a, err := pi.New(t.TempDir(), "")
		if err != nil {
			t.Fatal(err)
		}
		a.Holder = []string{bin, "agent-hold"}
		a.Holds = holds
		return app.Offered{ID: "pi", Name: "Pi", Agent: a}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	node := app.NewRealNode(t, ctx, t.TempDir(), offered())
	defer node.Stop(nil)
	if err := node.Do("node.setStart", &apppb.StartSettings{Auto: true}); err != nil {
		t.Fatal(err)
	}
	if err := node.Do("session.startFlow", &apppb.StartFlow{Id: id, Agent: "pi", Cwd: t.TempDir(), Permission: "ask", Prompts: []string{"Plan", "Apply", "Review"}, PauseBefore: []uint32{3}}); err != nil {
		t.Fatal(err)
	}
	pending := func() *apppb.Request {
		var request *apppb.Request
		poll(t, 15*time.Second, "approval", func() bool {
			for _, r := range node.Requests() {
				if r.GetSessionId() == id && r.GetPermission() != nil {
					request = r
					return true
				}
			}
			return false
		})
		return request
	}
	pending()
	node.Restart(app.ErrDetached, offered())
	req := pending()
	if !node.Session(id).GetPromptFlow() || len(node.Queue(id)) != 1 || len(model.Requests()) != 2 {
		t.Fatal("flow did not wait for approval across restart")
	}
	if err := node.Do("request.answer", &apppb.AnswerRequest{RequestId: req.GetId(), OptionId: "allow"}); err != nil {
		t.Fatal(err)
	}
	poll(t, 15*time.Second, "checkpoint", func() bool {
		return node.Turn(id, 2).GetOutcome() != nil && node.Session(id).GetState() == apppb.SessionState_SESSION_STATE_IDLE
	})
	queued := node.Queue(id)
	if len(queued) != 1 || queued[0].Text != "Review" || len(model.Requests()) != 3 {
		t.Fatal("review did not wait for confirmation")
	}
	if err := node.Do("queue.remove", &apppb.Unqueue{
		SessionId: id, Id: queued[0].Id, Run: true,
		Decision: &apppb.FlowDecision{Prompt: "Review", Text: "Check the imports first."},
	}); err != nil {
		t.Fatal(err)
	}
	poll(t, 15*time.Second, "review", func() bool { return node.Turn(id, 3).GetOutcome() != nil })
	var replies []string
	for _, item := range node.Items(id) {
		if text := item.GetAgent().GetText(); text != "" {
			replies = append(replies, text)
		}
	}
	if !slices.Equal(replies, []string{"Plan result", "Implementation result", "Review result"}) || len(model.Requests()) != 4 {
		t.Fatalf("got %v after %d requests", replies, len(model.Requests()))
	}
}
