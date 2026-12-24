package claude

import (
	"encoding/json"
	"os"
	"time"
)

// registerHooks keeps whether initialize asked for a Stop hook.
func (f *fake) registerHooks(raw json.RawMessage) {
	var req struct {
		Hooks struct {
			Stop []struct {
				IDs []string `json:"hookCallbackIds"`
			} `json:"Stop"`
		} `json:"hooks"`
	}
	_ = json.Unmarshal(raw, &req)
	if len(req.Hooks.Stop) == 1 && len(req.Hooks.Stop[0].IDs) == 1 {
		f.hook = req.Hooks.Stop[0].IDs[0]
	}
}

// workInFlight is what a release that lists its wakeups as it starts says.
func workInFlight() any {
	crons := os.Getenv("VANDRA_FAKE_CRONS")
	if crons == "" {
		return nil
	}
	return map[string]any{"background_tasks": 0, "session_cron_list": json.RawMessage(crons), "busy": false}
}

// stops ends a turn as Claude Code does, giving the Stop hook what is
// scheduled and holding the result until it is answered.
func (f *fake) stops(crons ...any) { f.stopsListing(append([]any{}, crons...)) }

func (f *fake) stopsListing(crons any) {
	if f.hook != "" {
		f.write(map[string]any{"type": "control_request", "request_id": "hook-" + newID(), "request": map[string]any{
			"subtype": "hook_callback", "callback_id": f.hook, "input": map[string]any{
				"hook_event_name": "Stop", "session_crons": crons, "background_tasks": []any{},
			},
		}})
		if string(<-f.hookAnswers) != "{}" {
			os.Exit(6)
		}
	}
	f.result("success", false, "")
}

func (f *fake) calls(msg, tool string) { f.callsWith(msg, tool, map[string]any{}) }

func (f *fake) callsWith(msg, tool string, input map[string]any) {
	f.assistant(newID(), msg, map[string]any{"type": "tool_use", "id": "toolu_" + newID(), "name": tool, "input": input})
}

// repeating is what CronCreate repeats, its time as 2.1.355 gives it.
func repeating() map[string]any {
	return map[string]any{"id": "job", "schedule": "17 3 * * *", "recurring": true, "prompt": "synthetic",
		"next_fire_at": float64(time.Now().Add(time.Hour).UnixMilli()) + 0.0283}
}

// wakeupTurn runs the turns that schedule wakeups, and says whether
// prompt is one.
func (f *fake) wakeupTurn(prompt, msg string) bool {
	switch prompt {
	case "cron":
		f.calls(msg, "CronCreate")
		f.stops(repeating())
	case "cron-by-subagent", "cron-by-subagent-unreadable":
		// Its calls are in a transcript of its own.
		f.write(map[string]any{"type": "assistant", "uuid": newID(), "session_id": f.session, "parent_tool_use_id": "toolu_x",
			"message": map[string]any{"id": "msg_sub", "content": []any{map[string]any{"type": "tool_use", "id": "toolu_sub", "name": "CronCreate", "input": map[string]any{}}}}})
		if prompt == "cron-by-subagent" {
			f.stops(repeating())
		} else {
			f.stopsListing(map[string]any{"jobs": []any{repeating()}})
		}
	case "cron-durable":
		// Saved in the project, and in no list.
		f.callsWith(msg, "CronCreate", map[string]any{"durable": true})
		f.stops()
	case "cron-not-durable":
		f.callsWith(msg, "CronCreate", map[string]any{"durable": false})
		f.stops()
	case "cron-cancelled":
		f.calls(msg, "CronDelete")
		f.stops()
	case "cron-interrupted", "nothing-interrupted":
		if prompt == "cron-interrupted" {
			f.calls(msg, "CronCreate")
		}
		f.log("scheduled")
		<-f.interrupt
		f.result("error_during_execution", true, "")
	case "wakeup":
		// Due once, at a time this release does not give.
		f.calls(msg, "ScheduleWakeup")
		f.stops(map[string]any{"id": "job", "schedule": "38 3 * * *", "recurring": false, "prompt": "synthetic"})
		<-f.fire
		f.turn(newID(), "wakeup-fired")
	case "wakeup-fired":
		f.stops()
	default:
		return false
	}
	return true
}
