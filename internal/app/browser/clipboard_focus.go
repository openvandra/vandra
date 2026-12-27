package browser

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"
)

var clipboardTransaction atomic.Uint64

type clipboardDocument struct {
	page    *Page
	node    string
	backend int
	group   string
	native  bool
}

// waitDocumentFocus resolves once the document holds window focus, catching
// the asynchronous focus delivery that follows Page.bringToFront across
// renderer processes without polling or arbitrary delays.
const waitDocumentFocus = `(() => {
  if (document.hasFocus()) return true;
  window.__vandraFocusWait?.();
  return new Promise((resolve) => {
    const cancel = () => {
      removeEventListener('focus', done, true);
      if (window.__vandraFocusWait === cancel) window.__vandraFocusWait = null;
    };
    const done = () => {
      if (!document.hasFocus()) return;
      cancel();
      resolve(true);
    };
    window.__vandraFocusWait = cancel;
    addEventListener('focus', done, true);
    if (document.hasFocus()) done();
  });
})()`

// Resolve closed shadow roots and iframe owners through CDP, not page hooks.
// Every returned object belongs to its document; navigation invalidates it.
func (p *Page) clipboardTarget(ctx context.Context, frames bool) (*clipboardDocument, func()) {
	return p.resolveClipboardTarget(ctx, frames, false)
}

func (p *Page) resolveClipboardTarget(ctx context.Context, frames, waitFocus bool) (*clipboardDocument, func()) {
	group := fmt.Sprintf("vandraClipboard-%d", clipboardTransaction.Add(1))
	pages := []*Page{p}
	var attached []string
	cleanup := func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		released := map[string]bool{}
		for _, page := range pages {
			if !released[page.session] {
				_ = page.Call(cctx, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": group}, nil)
				released[page.session] = true
			}
		}
		for _, session := range attached {
			_ = p.b.c.call(cctx, "", "Target.detachFromTarget", map[string]any{"sessionId": session}, nil)
		}
	}
	page := p
	id, err := page.helperContext(ctx)
	if err != nil || id == 0 {
		return nil, cleanup
	}
	type object struct {
		ID      string `json:"objectId"`
		Subtype string `json:"subtype"`
	}
	var active struct {
		Result object `json:"result"`
	}
	focused := false
	load := func() bool {
		focused = false
		if page.evaluate(ctx, id, "document.hasFocus()", &focused) != nil {
			return false
		}
		if !focused && !waitFocus {
			return false
		}
		active.Result = object{}
		return page.Call(ctx, "Runtime.evaluate", map[string]any{"contextId": id, "expression": "document.activeElement", "objectGroup": group}, &active) == nil
	}
	if !load() {
		return nil, cleanup
	}
	waited := false
	// Bound both shadow-root and frame traversal.
	for range 32 {
		if active.Result.ID == "" {
			return nil, cleanup
		}
		var described struct {
			Node struct {
				Name  string `json:"localName"`
				ID    int    `json:"backendNodeId"`
				Frame string `json:"frameId"`
				Roots []struct {
					ID int `json:"backendNodeId"`
				} `json:"shadowRoots"`
			} `json:"node"`
		}
		if page.Call(ctx, "DOM.describeNode", map[string]any{"objectId": active.Result.ID, "depth": 1, "pierce": true}, &described) != nil {
			return nil, cleanup
		}
		node := described.Node
		if node.Name == "" {
			return nil, cleanup
		}
		if node.Name == "iframe" || node.Name == "frame" {
			if !frames {
				return &clipboardDocument{native: true, page: page, node: active.Result.ID, backend: node.ID, group: group}, cleanup
			}
			if node.Frame == "" {
				return nil, cleanup
			}
			child := &Page{b: p.b, session: page.session, frameID: node.Frame, life: p.life}
			next, err := child.helperContext(ctx)
			if err != nil {
				var session struct {
					ID string `json:"sessionId"`
				}
				if p.b.c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": node.Frame, "flatten": true}, &session) != nil {
					return nil, cleanup
				}
				attached = append(attached, session.ID)
				child.session = session.ID
				if child.Call(ctx, "Page.enable", nil, nil) != nil {
					return nil, cleanup
				}
				next, err = child.helperContext(ctx)
			}
			pages = append(pages, child)
			if err != nil || next == 0 {
				return nil, cleanup
			}
			page, id = child, next
			if !load() {
				return nil, cleanup
			}
			continue
		}
		result := &clipboardDocument{page: page, node: active.Result.ID, backend: node.ID, group: group}
		leaf := len(node.Roots) == 0
		if !leaf {
			if len(node.Roots) != 1 || node.Roots[0].ID == 0 {
				return nil, cleanup
			}
			var root struct {
				Object object `json:"object"`
			}
			if page.Call(ctx, "DOM.resolveNode", map[string]any{"backendNodeId": node.Roots[0].ID, "executionContextId": id, "objectGroup": group}, &root) != nil || root.Object.ID == "" {
				return nil, cleanup
			}
			active.Result = object{}
			if page.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": root.Object.ID, "functionDeclaration": "function(){return this.activeElement}", "objectGroup": group}, &active) != nil {
				return nil, cleanup
			}
			leaf = active.Result.Subtype == "null"
		}
		if !leaf {
			continue
		}
		if focused {
			return result, cleanup
		}
		if !waitFocus || waited {
			return nil, cleanup
		}
		var ok bool
		if page.evaluate(ctx, id, waitDocumentFocus, &ok) != nil || !ok {
			return nil, cleanup
		}
		waited = true
		if !load() {
			return nil, cleanup
		}
	}
	return nil, cleanup
}
