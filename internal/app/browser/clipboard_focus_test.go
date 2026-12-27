package browser

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPasteDropsWhenInitialFocusDocumentChanged(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	replies := make(chan []byte, 1)
	defer close(replies)
	inserted := false
	conn := newConn(func() ([]byte, error) {
		data, ok := <-replies
		if !ok {
			return nil, ErrClosed
		}
		return data, nil
	}, func(_ context.Context, data []byte) error {
		var request message
		if err := json.Unmarshal(data, &request); err != nil {
			return err
		}
		reply := message{ID: request.ID, Result: json.RawMessage(`{}`)}
		switch request.Method {
		case "Page.createIsolatedWorld":
			reply.Error = &Error{Code: -32000, Message: "document changed"}
		case "Runtime.releaseObjectGroup":
		case "Input.insertText":
			inserted = true
		default:
			t.Errorf("uncertain frame focus exposed text through %s", request.Method)
		}
		encoded, _ := json.Marshal(reply)
		replies <- encoded
		return nil
	}, nil)
	p := &Page{b: &Browser{c: conn}, session: "page", frameID: "main", life: ctx}
	if err := p.Paste(ctx, Clip{Text: "synthetic private text"}); err != nil {
		t.Fatal(err)
	}
	if inserted {
		t.Fatal("changed initial focus received native insertion")
	}
}

func TestClipboardCopyWaitsForCrossOriginFrameFocusAfterBringToFront(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	replies := make(chan []byte, 1)
	defer close(replies)
	childFocused := false
	waitedFocus := 0
	inserted := false
	conn := newConn(func() ([]byte, error) {
		data, ok := <-replies
		if !ok {
			return nil, ErrClosed
		}
		return data, nil
	}, func(_ context.Context, data []byte) error {
		var request message
		if err := json.Unmarshal(data, &request); err != nil {
			return err
		}
		reply := message{ID: request.ID, Result: json.RawMessage(`{}`)}
		switch request.Method {
		case "Page.bringToFront", "Page.enable", "Input.dispatchKeyEvent", "Runtime.releaseObjectGroup", "Target.detachFromTarget":
		case "Input.insertText":
			inserted = true
		case "Page.createIsolatedWorld":
			var params struct {
				FrameID string `json:"frameId"`
			}
			_ = json.Unmarshal(request.Params, &params)
			switch {
			case request.Session == "page" && params.FrameID == "main":
				reply.Result = json.RawMessage(`{"executionContextId":1}`)
			case request.Session == "child" && params.FrameID == "child-frame":
				reply.Result = json.RawMessage(`{"executionContextId":2}`)
			default:
				reply.Error = &Error{Code: -32000, Message: "cross-origin frame"}
			}
		case "Target.attachToTarget":
			reply.Result, _ = json.Marshal(struct {
				Session string `json:"sessionId"`
			}{Session: "child"})
		case "Runtime.evaluate":
			var params struct {
				Expression   string `json:"expression"`
				AwaitPromise bool   `json:"awaitPromise"`
			}
			_ = json.Unmarshal(request.Params, &params)
			switch params.Expression {
			case "document.hasFocus()":
				if request.Session == "child" && childFocused {
					reply.Result = json.RawMessage(`{"result":{"value":true}}`)
				} else {
					reply.Result = json.RawMessage(`{"result":{"value":false}}`)
				}
			case "document.activeElement":
				if request.Session == "page" {
					reply.Result = json.RawMessage(`{"result":{"objectId":"iframe-obj"}}`)
				} else {
					reply.Result = json.RawMessage(`{"result":{"objectId":"input-obj"}}`)
				}
			case waitDocumentFocus:
				if request.Session != "child" || !params.AwaitPromise {
					t.Errorf("unexpected focus wait on session %q awaitPromise=%v", request.Session, params.AwaitPromise)
				}
				waitedFocus++
				childFocused = true
				reply.Result = json.RawMessage(`{"result":{"value":true}}`)
			default:
				t.Errorf("unexpected Runtime.evaluate: %s", params.Expression)
			}
		case "DOM.describeNode":
			if request.Session == "page" {
				reply.Result = json.RawMessage(`{"node":{"localName":"iframe","backendNodeId":10,"frameId":"child-frame"}}`)
			} else {
				reply.Result = json.RawMessage(`{"node":{"localName":"input","backendNodeId":20}}`)
			}
		case "DOM.resolveNode":
			reply.Result = json.RawMessage(`{"object":{"objectId":"main-input"}}`)
		case "Runtime.callFunctionOn":
			var params struct {
				Function string `json:"functionDeclaration"`
			}
			_ = json.Unmarshal(request.Params, &params)
			if strings.Contains(params.Function, ".begin()") {
				reply.Result = json.RawMessage(`{"result":{"value":1}}`)
			} else {
				reply.Result = json.RawMessage(`{"result":{"value":{"text":"embedded selection"}}}`)
			}
		default:
			t.Errorf("unexpected CDP call %s", request.Method)
		}
		encoded, _ := json.Marshal(reply)
		replies <- encoded
		return nil
	}, nil)
	p := &Page{b: &Browser{c: conn}, session: "page", frameID: "main", life: ctx}
	clip, err := p.Copy(ctx)
	if err != nil || clip.Text != "embedded selection" {
		t.Fatalf("copy %q, want %q: %v", clip.Text, "embedded selection", err)
	}
	if waitedFocus != 1 {
		t.Fatalf("waited for focus %d times, want 1", waitedFocus)
	}
	// Paste does not bring the tab to front and must still drop immediately when unfocused.
	childFocused = false
	if err := p.Paste(ctx, Clip{Text: "private"}); err != nil {
		t.Fatal(err)
	}
	if waitedFocus != 1 || inserted {
		t.Fatalf("unfocused paste waited=%d inserted=%v", waitedFocus, inserted)
	}
}
