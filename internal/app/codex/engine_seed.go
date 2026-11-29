package codex

import (
	"context"
	"encoding/base64"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
)

// seed gives the run's thread the conversation so far as its own history,
// as Responses API items: what was said, the calls made and their results.
// Thinking is left out: it was another engine's, signed for it alone.
func (r *run) seed(ctx context.Context, history []*apppb.BridgeItem) error {
	codexName := make(map[string]string, len(r.tools))
	for codex, theirs := range r.tools {
		codexName[theirs] = codex
	}
	var items []any
	var user []any
	flush := func() {
		if len(user) != 0 {
			items = append(items, map[string]any{"type": "message", "role": "user", "content": user})
			user = nil
		}
	}
	image := func(img *apppb.BridgeImage) map[string]any {
		return map[string]any{"type": "input_image", "image_url": "data:" + img.GetMediaType() + ";base64," + base64.StdEncoding.EncodeToString(img.GetData())}
	}
	for _, it := range history {
		switch k := it.GetKind().(type) {
		case *apppb.BridgeItem_User:
			user = append(user, map[string]any{"type": "input_text", "text": k.User})
		case *apppb.BridgeItem_Image:
			user = append(user, image(k.Image))
		case *apppb.BridgeItem_Assistant:
			flush()
			items = append(items, map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": k.Assistant}}})
		case *apppb.BridgeItem_Call:
			flush()
			name := k.Call.GetName()
			if n, ok := codexName[name]; ok {
				name = n
			}
			items = append(items, map[string]any{"type": "function_call", "call_id": k.Call.GetId(), "name": name, "arguments": k.Call.GetArguments()})
		case *apppb.BridgeItem_Result:
			flush()
			var output any = k.Result.GetText()
			if imgs := k.Result.GetImages(); len(imgs) != 0 {
				parts := []any{map[string]any{"type": "input_text", "text": k.Result.GetText()}}
				for _, img := range imgs {
					parts = append(parts, image(img))
				}
				output = parts
			}
			items = append(items, map[string]any{"type": "function_call_output", "call_id": k.Result.GetCallId(), "output": output})
		}
	}
	flush()
	if len(items) == 0 {
		return nil
	}
	if err := bridgeconv.Fits(bridgeconv.EstimateItems(history), r.windows.Of(r.model)); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	return r.p.call(ctx, "thread/inject_items", map[string]any{"threadId": r.thread, "items": items}, nil)
}
