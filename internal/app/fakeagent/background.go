package fakeagent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/openvandra/vandra/internal/app"
)

const (
	// BackgroundPrefix starts a prompt "background <task>" that makes the
	// agent leave a subagent on the task running in the background.
	BackgroundPrefix = "background "
	// NotifyPrefix starts a prompt "notify <task>" that tells the agent
	// the subagent on the task has ended, as Claude Code does.
	NotifyPrefix = "notify "
)

// backgroundCall names the call that leaves a subagent on task running,
// the same for its start and its end.
func backgroundCall(task string) string {
	sum := sha256.Sum256([]byte(task))
	return "bg-" + hex.EncodeToString(sum[:6])
}

// background starts or ends a background subagent, if prompt asks.
func (a Agent) background(ctx context.Context, enc *json.Encoder, prompt string, out app.Output) error {
	if task, ok := strings.CutPrefix(prompt, BackgroundPrefix); ok {
		input, _ := json.Marshal(map[string]any{"description": task, "run_in_background": true})
		return a.run(ctx, enc, line{Role: "tool", Text: task, Delegate: true, Input: string(input), CallID: backgroundCall(task)}, out)
	}
	if task, ok := strings.CutPrefix(prompt, NotifyPrefix); ok {
		news := line{ID: newID(), Role: "task", CallID: backgroundCall(task), Text: `Agent "` + task + `" finished`,
			Result: "No blocking issues. **Five** minor notes:\n\n1. A test gap.\n2. A naming nit."}
		if err := out.Live(app.Live{Item: item(news)}); err != nil {
			return err
		}
		return enc.Encode(news)
	}
	return nil
}
