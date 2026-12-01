package browser

import (
	"context"
	"time"
)

// mainFrameFocused authorizes exposing pasted text to the top document.
// CDP resolves closed shadow roots that page scripts cannot inspect. Walking
// that focus path also finds out-of-process iframe owners, which the main
// session's Page.getFrameTree can omit. Unknown focus uses native insertion.
func (p *Page) mainFrameFocused(ctx context.Context) bool {
	id, err := p.helperContext(ctx)
	if err != nil || id == 0 {
		return false
	}
	var focused bool
	if p.evaluate(ctx, id, "document.hasFocus()", &focused) != nil || !focused {
		return false
	}
	const group = "vandraPasteFocus"
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = p.Call(cleanup, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": group}, nil)
	}()
	type object struct {
		ID      string `json:"objectId"`
		Subtype string `json:"subtype"`
	}
	var active struct {
		Result object `json:"result"`
	}
	if p.Call(ctx, "Runtime.evaluate", map[string]any{"contextId": id, "expression": "document.activeElement", "objectGroup": group}, &active) != nil {
		return false
	}
	// Bound protocol work even for a page nesting many shadow roots.
	for range 32 {
		if active.Result.ID == "" {
			return false
		}
		var described struct {
			Node struct {
				Name  string `json:"localName"`
				Roots []struct {
					ID int `json:"backendNodeId"`
				} `json:"shadowRoots"`
			} `json:"node"`
		}
		if p.Call(ctx, "DOM.describeNode", map[string]any{"objectId": active.Result.ID, "depth": 1, "pierce": true}, &described) != nil {
			return false
		}
		node := described.Node
		if node.Name == "" || node.Name == "iframe" || node.Name == "frame" {
			return false
		}
		if len(node.Roots) == 0 {
			return true
		}
		if len(node.Roots) != 1 || node.Roots[0].ID == 0 {
			return false
		}
		var root struct {
			Object object `json:"object"`
		}
		if p.Call(ctx, "DOM.resolveNode", map[string]any{"backendNodeId": node.Roots[0].ID, "executionContextId": id, "objectGroup": group}, &root) != nil || root.Object.ID == "" {
			return false
		}
		if p.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": root.Object.ID, "functionDeclaration": "function(){return this.activeElement}", "objectGroup": group}, &active) != nil {
			return false
		}
		if active.Result.Subtype == "null" {
			return true
		}
	}
	return false
}
