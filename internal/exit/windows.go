package exit

import (
	"sync"

	"github.com/Bowl42/vandra/internal/apppb"
)

// maxWindows bounds the model windows an Exit keeps.
const maxWindows = 256

// maxWindow bounds a window kept, in tokens.
const maxWindow = 1 << 40

type windowKey struct{ agent, provider, model string }

// Windows are the context windows of the models this Exit lends, as its
// engines reported them answering turns: learned from what they already
// say, never asked of the model's provider.
type Windows struct {
	mu sync.Mutex
	m  map[windowKey]int64
}

// Learn keeps model's window, answered by agent with provider.
func (w *Windows) Learn(agent, provider, model string, n int64) {
	if w == nil || n <= 0 || n > maxWindow {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m == nil {
		w.m = map[windowKey]int64{}
	}
	k := windowKey{agent, provider, model}
	if _, ok := w.m[k]; ok || len(w.m) < maxWindows {
		w.m[k] = n
	}
}

// of are agent's windows.
func (w *Windows) of(agent string) []*apppb.EngineWindow {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []*apppb.EngineWindow
	for k, n := range w.m {
		if k.agent == agent {
			out = append(out, &apppb.EngineWindow{Provider: k.provider, Model: k.model, Window: n})
		}
	}
	return out
}
