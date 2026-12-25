package pi

import (
	"encoding/json"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// maxRunning bounds the tools whose output is followed at once.
	maxRunning = 16
	// retryID and noticeID are the live items of pi retrying its model and
	// of an extension's latest notice: one each, replaced as they change.
	retryID  = "retry"
	noticeID = "notice"
)

// activity is what pi says of a turn as it runs beyond its messages: its
// tools' output so far and its retries.
type activity struct {
	// running holds each running tool's latest output, until shown.
	running map[string]*running
}

type running struct {
	out   app.RunningOutput
	dirty bool
}

// event takes one of pi's events about tools and retries.
func (a *activity) event(r record, out app.Output) {
	switch r.Type {
	case "tool_execution_update":
		a.update(r)
	case "tool_execution_end":
		var e struct {
			ID string `json:"toolCallId"`
		}
		if json.Unmarshal(r.raw, &e) == nil {
			delete(a.running, e.ID)
		}
	case "auto_retry_start":
		var e struct {
			Attempt uint32 `json:"attempt"`
			Max     uint32 `json:"maxAttempts"`
			DelayMs int64  `json:"delayMs"`
			Error   string `json:"errorMessage"`
		}
		if json.Unmarshal(r.raw, &e) != nil {
			return
		}
		retry := &apppb.AgentRetry{Attempt: e.Attempt, Max: e.Max, DelayMs: e.DelayMs, Error: truncate(e.Error, maxTitle)}
		_ = out.Live(app.Live{Item: &apppb.Item{Id: retryID, Kind: &apppb.Item_Retry{Retry: retry}}})
	case "auto_retry_end":
		_ = out.Live(app.Live{Replaces: retryID})
	}
}

// update takes what a running tool printed so far, which pi gives whole
// each time, to show on the next flush; nested calls of an extension's
// are in no transcript.
func (a *activity) update(r record) {
	var e struct {
		ID      string `json:"toolCallId"`
		Parent  string `json:"parentToolCallId"`
		Partial struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"partialResult"`
	}
	if json.Unmarshal(r.raw, &e) != nil || e.ID == "" || e.Parent != "" {
		return
	}
	run := a.running[e.ID]
	if run == nil {
		if len(a.running) >= maxRunning {
			return
		}
		if a.running == nil {
			a.running = map[string]*running{}
		}
		run = &running{}
		a.running[e.ID] = run
	}
	run.out = app.RunningOutput{}
	for _, c := range e.Partial.Content {
		if c.Type == "text" {
			run.out.Add(c.Text)
		}
	}
	run.dirty = true
}

// flush shows the output of tools that printed since the last flush.
func (a *activity) flush(out app.Output) {
	for id, run := range a.running {
		if run.dirty {
			run.dirty = false
			_ = out.Live(app.Live{Item: &apppb.Item{Id: "r" + id, Kind: &apppb.Item_ToolResult{ToolResult: run.out.Result(id)}}})
		}
	}
}

// notified shows an extension's notice, the latest only.
func notified(q uiRequest, kind string, out app.Output) {
	_ = out.Live(app.Live{Item: notice(noticeID, q.Message, kind == "error")})
}
