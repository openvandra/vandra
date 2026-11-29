package bridgeconv

import (
	"fmt"
	"sync"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// maxWindows bounds the models whose context window an engine keeps.
const maxWindows = 64

// Windows are the context windows of the models an engine answered with,
// in tokens, as its agent told them, by the model as the engine asks it.
type Windows struct {
	mu sync.Mutex
	m  map[string]int64
}

// Learn keeps model's window.
func (w *Windows) Learn(model string, n int64) {
	if n <= 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m == nil {
		w.m = map[string]int64{}
	}
	if _, ok := w.m[model]; ok || len(w.m) < maxWindows {
		w.m[model] = n
	}
}

// Of is model's window; 0 if not known yet.
func (w *Windows) Of(model string) int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.m[model]
}

// imageTokens is about what an image takes of a context.
const imageTokens = 1600

// Estimate is about how many tokens in takes, at four bytes of text a
// token.
func Estimate(in Input) int64 {
	var n int64
	for _, p := range in.Message {
		n += int64(len(p.Text)) / 4
		if p.Image != nil {
			n += imageTokens
		}
	}
	return n
}

// EstimateItems is about how many tokens items take.
func EstimateItems(items []*apppb.BridgeItem) int64 {
	var n int64
	for _, it := range items {
		switch k := it.GetKind().(type) {
		case *apppb.BridgeItem_User:
			n += int64(len(k.User)) / 4
		case *apppb.BridgeItem_Assistant:
			n += int64(len(k.Assistant)) / 4
		case *apppb.BridgeItem_Image:
			n += imageTokens
		case *apppb.BridgeItem_Call:
			n += int64(len(k.Call.GetName())+len(k.Call.GetArguments())) / 4
		case *apppb.BridgeItem_Result:
			n += int64(len(k.Result.GetText()))/4 + imageTokens*int64(len(k.Result.GetImages()))
		}
	}
	return n
}

// Fits refuses a conversation of about tokens a new run would be given
// that is longer than window, where it is known: the requester is to
// compact first.
func Fits(tokens, window int64) error {
	if window <= 0 || tokens <= window {
		return nil
	}
	return &Refusal{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, Msg: fmt.Sprintf(
		"the conversation, about %d tokens, is longer than the %d-token context window of the model answering this bridge: compact it first", tokens, window)}
}
