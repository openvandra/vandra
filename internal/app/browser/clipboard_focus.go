package browser

import (
	"context"
	"time"
)

// clipboardTarget resolves the focused element in a document-bound isolated world.
// CDP resolves closed shadow roots that page scripts cannot inspect. Walking
// that focus path also finds out-of-process iframe owners, which the main
// session's Page.getFrameTree can omit. Unknown focus uses native insertion.
func (p *Page) clipboardTarget(ctx context.Context) (int, string) {
	id, err := p.helperContext(ctx)
	if err != nil || id == 0 {
		return 0, ""
	}
	var focused bool
	if p.evaluate(ctx, id, "document.hasFocus()", &focused) != nil || !focused {
		return 0, ""
	}
	const group = "vandraPasteFocus"

	type object struct {
		ID      string `json:"objectId"`
		Subtype string `json:"subtype"`
	}
	var active struct {
		Result object `json:"result"`
	}
	if p.Call(ctx, "Runtime.evaluate", map[string]any{"contextId": id, "expression": "document.activeElement", "objectGroup": group}, &active) != nil {
		return 0, ""
	}
	// Bound protocol work even for a page nesting many shadow roots.
	for range 32 {
		if active.Result.ID == "" {
			return 0, ""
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
			return 0, ""
		}
		node := described.Node
		if node.Name == "" || node.Name == "iframe" || node.Name == "frame" {
			return 0, ""
		}
		if len(node.Roots) == 0 {
			return id, active.Result.ID
		}
		if len(node.Roots) != 1 || node.Roots[0].ID == 0 {
			return 0, ""
		}
		var root struct {
			Object object `json:"object"`
		}
		if p.Call(ctx, "DOM.resolveNode", map[string]any{"backendNodeId": node.Roots[0].ID, "executionContextId": id, "objectGroup": group}, &root) != nil || root.Object.ID == "" {
			return 0, ""
		}
		host := active.Result.ID
		active.Result = object{}
		if p.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": root.Object.ID, "functionDeclaration": "function(){return this.activeElement}", "objectGroup": group}, &active) != nil {
			return 0, ""
		}
		if active.Result.Subtype == "null" {
			return id, host
		}
	}
	return 0, ""
}

func (p *Page) releaseClipboardObjects(ctx context.Context) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	_ = p.Call(cleanup, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": "vandraPasteFocus"}, nil)
}
