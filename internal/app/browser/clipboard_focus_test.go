package browser

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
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

// Focus reaches the frame of another process after Chrome says the tab is in
// front. Copy waits for it, leaving the clipboard to other gestures.
func TestCopyWaitsForTheFocusOfATabBroughtToFront(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	replies := make(chan []byte, 1)
	defer close(replies)
	var mu sync.Mutex
	focused := false
	unfocused := make(chan struct{})
	var once sync.Once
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
		var params struct {
			Frame      string `json:"frameId"`
			Context    int    `json:"contextId"`
			Expression string `json:"expression"`
			Function   string `json:"functionDeclaration"`
			Object     string `json:"objectId"`
			Backend    int    `json:"backendNodeId"`
		}
		_ = json.Unmarshal(request.Params, &params)
		child := request.Session == "child"
		reply := message{ID: request.ID, Result: json.RawMessage(`{}`)}
		switch request.Method {
		case "Page.createIsolatedWorld":
			switch {
			case !child && params.Frame == "main":
				reply.Result = json.RawMessage(`{"executionContextId":1}`)
			case child && params.Frame == "frame":
				reply.Result = json.RawMessage(`{"executionContextId":2}`)
			default:
				reply.Error = &Error{Code: -32000, Message: "frame of another process"}
			}
		case "Target.attachToTarget":
			reply.Result, _ = json.Marshal(struct {
				Session string `json:"sessionId"`
			}{Session: "child"})
		case "Runtime.evaluate":
			want := 1
			if child {
				want = 2
			}
			if params.Context != want {
				t.Errorf("%s ran in context %d of session %q", params.Expression, params.Context, request.Session)
			}
			switch {
			case params.Expression == "document.hasFocus()":
				mu.Lock()
				has := focused || !child
				mu.Unlock()
				if !has {
					once.Do(func() { close(unfocused) })
				}
				reply.Result, _ = json.Marshal(map[string]any{"result": map[string]any{"value": has}})
			case child:
				reply.Result = json.RawMessage(`{"result":{"objectId":"input"}}`)
			default:
				reply.Result = json.RawMessage(`{"result":{"objectId":"iframe"}}`)
			}
		case "DOM.describeNode":
			if child {
				reply.Result = json.RawMessage(`{"node":{"localName":"input","backendNodeId":20}}`)
			} else {
				reply.Result = json.RawMessage(`{"node":{"localName":"iframe","backendNodeId":10,"frameId":"frame"}}`)
			}
		case "DOM.resolveNode":
			if !child || params.Backend != 20 {
				t.Errorf("resolved node %d of session %q", params.Backend, request.Session)
			}
			reply.Result = json.RawMessage(`{"object":{"objectId":"selected"}}`)
		case "Runtime.callFunctionOn":
			if !child || params.Object != "selected" {
				t.Errorf("read object %q of session %q", params.Object, request.Session)
			}
			if strings.Contains(params.Function, ".begin()") {
				reply.Result = json.RawMessage(`{"result":{"value":1}}`)
			} else {
				reply.Result = json.RawMessage(`{"result":{"value":{"text":"embedded selection"}}}`)
			}
		}
		encoded, _ := json.Marshal(reply)
		replies <- encoded
		return nil
	}, nil)
	p := &Page{b: &Browser{c: conn}, session: "page", frameID: "main", life: ctx}
	type copied struct {
		clip Clip
		err  error
	}
	done := make(chan copied, 1)
	go func() {
		clip, err := p.Copy(ctx)
		done <- copied{clip, err}
	}()
	select {
	case <-unfocused:
	case <-ctx.Done():
		t.Fatal("copy never looked for the focus")
	}
	for range 2 {
		if err := p.lockClipboard(ctx); err != nil {
			t.Fatalf("the waiting copy kept the clipboard: %v", err)
		}
		p.unlockClipboard()
	}
	mu.Lock()
	focused = true
	mu.Unlock()
	if got := <-done; got.err != nil || got.clip.Text != "embedded selection" {
		t.Fatalf("copied %q: %v", got.clip.Text, got.err)
	}
}

// A page that never gets focus gives nothing once the gesture's time is up.
func TestCopyGivesUpWithoutFocus(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	replies := make(chan []byte, 1)
	defer close(replies)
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
			reply.Result = json.RawMessage(`{"executionContextId":1}`)
		case "Runtime.evaluate":
			reply.Result = json.RawMessage(`{"result":{"value":false}}`)
		case "Page.bringToFront", "Runtime.releaseObjectGroup":
		default:
			t.Errorf("unfocused page was sent %s", request.Method)
		}
		encoded, _ := json.Marshal(reply)
		replies <- encoded
		return nil
	}, nil)
	p := &Page{b: &Browser{c: conn}, session: "page", frameID: "main", life: ctx}
	if clip, err := p.Copy(ctx); err != nil || clip.Text != "" {
		t.Fatalf("copied %q: %v", clip.Text, err)
	}
	if err := p.lockClipboard(ctx); err != nil {
		t.Fatal(err)
	}
	p.unlockClipboard()
}
