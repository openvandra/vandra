package codex

import (
	"encoding/json"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// maxRunning bounds the commands of a turn whose output is followed at
// once; Codex runs few at a time.
const maxRunning = 16

// running is what a command printed so far, until it completes.
type running struct {
	out   app.RunningOutput
	dirty bool
}

// printed gathers what a command of the turn printed, shown on the next
// flush.
func (t *turn) printed(ev itemEvent) {
	if ev.TurnID != t.id || ev.ItemID == "" {
		return
	}
	r := t.running[ev.ItemID]
	if r == nil {
		if len(t.running) >= maxRunning {
			return
		}
		if t.running == nil {
			t.running = map[string]*running{}
		}
		r = &running{}
		t.running[ev.ItemID] = r
	}
	r.out.Add(ev.Delta)
	r.dirty = true
}

// flushRunning shows what commands printed since the last flush, as their
// results while they run.
func (t *turn) flushRunning() error {
	for id, r := range t.running {
		if !r.dirty {
			continue
		}
		r.dirty = false
		item := &apppb.Item{Id: resultID(id), Kind: &apppb.Item_ToolResult{ToolResult: r.out.Result(id)}}
		if err := t.out.Live(app.Live{Item: item}); err != nil {
			return err
		}
	}
	return nil
}

func (t *turn) retryID() string { return t.id + "/retry" }

// failed shows Codex retrying a request to its model that failed; one it
// does not retry ends the turn, which turn/completed reports.
func (t *turn) failed(params json.RawMessage) error {
	var p struct {
		TurnID string `json:"turnId"`
		Error  struct {
			Message string `json:"message"`
		} `json:"error"`
		WillRetry bool `json:"willRetry"`
	}
	if json.Unmarshal(params, &p) != nil || p.TurnID != t.id || !p.WillRetry {
		return nil
	}
	t.retries, t.retryOver = t.retries+1, false
	r := &apppb.AgentRetry{Attempt: t.retries, Error: truncate(p.Error.Message, maxTitle)}
	return t.out.Live(app.Live{Item: &apppb.Item{Id: t.retryID(), Kind: &apppb.Item_Retry{Retry: r}}})
}

// going ends a retry shown once ev, of the turn, says it goes on.
func (t *turn) going(ev itemEvent) error {
	if ev.TurnID != t.id || t.retries == 0 || t.retryOver {
		return nil
	}
	t.retryOver = true
	return t.out.Live(app.Live{Replaces: t.retryID()})
}
