package bridgewire

import (
	"encoding/json"

	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func (w *Writer) call(c *apppb.BridgeToolCall) (err error) {
	if err = w.closePart(); err != nil {
		return err
	}
	if err = w.start(); err != nil {
		return err
	}
	t := w.tools[c.GetName()]
	p := neutral.Part{Type: neutral.PartToolCall, Origin: w.api.Name(), ToolCall: &neutral.ToolCall{ID: c.GetId(), Name: c.GetName()}}
	if to, ok := w.calls[c.GetName()]; ok {
		p.ToolCall.Name, p.ToolCall.Namespace = to.name, to.namespace
	}
	args, parseErr := Object(json.RawMessage(c.GetArguments()))
	if parseErr != nil {
		return w.fail(&neutral.Error{Kind: neutral.ErrServer, Message: "invalid tool arguments"})
	}
	if t.Freeform {
		var wrapped struct {
			Input *string `json:"input"`
		}
		if json.Unmarshal([]byte(args), &wrapped) != nil || wrapped.Input == nil {
			return w.fail(&neutral.Error{Kind: neutral.ErrServer, Message: "invalid freeform tool input"})
		}
		args = *wrapped.Input
		p.ToolCall.Freeform = true
	}
	if err = w.emit(neutral.Event{Type: neutral.EventPartStart, Index: w.index, Part: &p}); err != nil {
		return err
	}
	if err = w.emit(neutral.Event{Type: neutral.EventDelta, Index: w.index, Delta: &neutral.Delta{Text: args}}); err != nil {
		return err
	}
	if t.Freeform {
		p.ToolCall.Input = args
	} else {
		p.ToolCall.Arguments = json.RawMessage(args)
	}
	err = w.emit(neutral.Event{Type: neutral.EventPartEnd, Index: w.index, Part: &p})
	w.index++
	return err
}
func (w *Writer) stop(stop *apppb.BridgeStop) (err error) {
	if err = w.closePart(); err != nil {
		return err
	}
	if err = w.start(); err != nil {
		return err
	}
	w.done = true
	w.response.StopReason = neutral.StopEnd
	switch stop.GetReason() {
	case apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL:
		w.response.StopReason = neutral.StopToolCall
	case apppb.BridgeStopReason_BRIDGE_STOP_REASON_LENGTH:
		w.response.StopReason = neutral.StopMaxTokens
	case apppb.BridgeStopReason_BRIDGE_STOP_REASON_REFUSED:
		w.response.StopReason = neutral.StopRefusal
	}
	if err = w.emit(neutral.Event{Type: neutral.EventEnd, Response: &w.response}); err != nil {
		return err
	}
	if w.req.Stream {
		return w.stream.Close()
	}
	resp, _ := w.acc.Response()
	body, _, encErr := w.api.EncodeResponse(w.w.Header(), resp, losses)
	if encErr != nil {
		return w.writeError(dialect.ErrorOf(encErr))
	}
	_, err = w.w.Write(body)
	return err
}
