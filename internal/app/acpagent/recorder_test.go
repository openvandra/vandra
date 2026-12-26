package acpagent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/acp"
)

// A replay of many pictures in one message keeps them within the bounds a
// prompt's pictures have, by bytes and by count.
func TestAReplayedMessagesPicturesAreBounded(t *testing.T) {
	var buf bytes.Buffer
	r := newRecorder(&Agent{}, &buf, nil)
	chunk := func(size int) {
		c, _ := json.Marshal(acp.ContentBlock{Type: "image", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(make([]byte, size))})
		r.update(acp.SessionUpdate{SessionUpdate: acp.UpdateUserChunk, Content: c})
	}
	for range 4 {
		chunk(maxImages / 3)
	}
	for range 2 * maxMessageImages {
		chunk(1)
	}
	if err := r.finish(); err != nil {
		t.Fatal(err)
	}
	var l line
	if err := json.Unmarshal(buf.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, im := range l.Images {
		total += len(im.Data)
	}
	if total > maxImages || len(l.Images) > maxMessageImages || len(l.Images) == 0 {
		t.Fatalf("%d pictures, %d bytes", len(l.Images), total)
	}
}

func TestRunningToolOutputIsLiveOnlyAndReplacedByItsResult(t *testing.T) {
	var saved bytes.Buffer
	out := &output{}
	r := newRecorder(&Agent{}, &saved, out)
	r.prompt("session")
	status := acp.ToolInProgress
	r.update(acp.SessionUpdate{SessionUpdate: acp.UpdateToolCall, ToolCallID: "task", Status: &status})
	progress := func(text string) {
		t.Helper()
		content, _ := json.Marshal([]acp.ToolCallContent{{Type: "content", Content: &acp.ContentBlock{Type: "text", Text: text}}})
		r.update(acp.SessionUpdate{SessionUpdate: acp.UpdateToolCallDelta, ToolCallID: "task", Content: content})
	}
	if len(out.live) != 1 || out.live[0].GetToolCall() == nil {
		t.Fatal("published a result without output")
	}
	progress("step one")
	first := out.live[len(out.live)-1]
	if got := first.GetToolResult(); !got.GetRunning() || got.GetOutput() != "step one" || got.GetCallId() != "task" {
		t.Fatalf("running output %v", first)
	}
	setStatus := func(status string) {
		r.update(acp.SessionUpdate{SessionUpdate: acp.UpdateToolCallDelta, ToolCallID: "task", Status: &status})
	}
	setStatus(acp.ToolPending)
	if len(out.withdrawn) != 1 || out.withdrawn[0] != first.Id || out.live[len(out.live)-1].GetToolResult() != nil {
		t.Fatalf("paused with stale progress: %v", out.withdrawn)
	}
	setStatus(acp.ToolInProgress)
	if resumed := out.live[len(out.live)-1]; resumed.GetId() != first.Id || resumed.GetToolResult().GetOutput() != "step one" {
		t.Fatalf("resumed with %v", resumed)
	}
	progress(strings.Repeat("a", 70000) + "tail")
	if got := out.live[len(out.live)-1].GetToolResult(); !got.GetOutputHeadCut() || !strings.HasSuffix(got.GetOutput(), "tail") {
		t.Fatalf("running output not bounded to the tail")
	}
	if saved.Len() != 0 {
		t.Fatal("progress was recorded as a completed tool")
	}
	done := acp.ToolFailed
	r.update(acp.SessionUpdate{SessionUpdate: acp.UpdateToolCallDelta, ToolCallID: "task", Status: &done,
		Content: json.RawMessage("[]"), RawOutput: json.RawMessage(`{"error":"stopped"}`)})
	last := out.live[len(out.live)-1]
	if len(out.withdrawn) != 1 || last.GetId() != first.GetId() || last.GetToolResult().GetRunning() || !last.GetToolResult().GetError() {
		t.Fatalf("final result %v", last)
	}
	items, err := ProjectLine(saved.Bytes())
	if err != nil || len(items) != 2 || items[1].GetToolResult().GetOutput() != `{"error":"stopped"}` {
		t.Fatalf("recording %v, %v", items, err)
	}
}
