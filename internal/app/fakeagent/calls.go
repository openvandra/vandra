package fakeagent

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/openvandra/vandra/internal/app"
)

// CallPrefix starts a prompt "call <tool> <arguments as JSON>" that makes
// the agent call one of the tools the Node offers.
const CallPrefix = "call "

// call runs the tool a "call" prompt names; it reports whether prompt was
// one, and a short reply acknowledging the call.
func (a Agent) call(ctx context.Context, enc *json.Encoder, prompt string, out app.Output) (string, bool, error) {
	rest, ok := strings.CutPrefix(prompt, CallPrefix)
	if !ok {
		return "", false, nil
	}
	tool, args, _ := strings.Cut(rest, " ")
	if args == "" {
		args = "{}"
	}
	c := line{ID: newID(), CallID: newID(), Role: "tool", NodeTool: tool, Text: args}
	if err := out.Live(app.Live{Item: item(c)}); err != nil {
		return "", true, err
	}
	if err := enc.Encode(c); err != nil {
		return "", true, err
	}
	got, err := out.Call(ctx, tool, json.RawMessage(args))
	if err != nil {
		if ctx.Err() != nil {
			return "", true, ctx.Err()
		}
		got = "error: " + err.Error()
	}
	result := line{ID: newID(), Role: "result", Text: got, CallID: c.CallID}
	if err := out.Live(app.Live{Item: item(result)}); err != nil {
		return "", true, err
	}
	return "Called " + tool + ".", true, enc.Encode(result)
}
