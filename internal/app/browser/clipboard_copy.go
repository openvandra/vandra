package browser

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	clipboardGestureWindow = time.Second
	clipboardFocusRetry    = 20 * time.Millisecond
)

func (p *Page) Copy(ctx context.Context) (Clip, error) {
	clip, _, err := p.ClipboardKey(ctx, Key{Type: "rawKeyDown", Key: "c", Code: "KeyC", KeyCode: 67})
	return clip, err
}

// ClipboardKey is called only for a viewer's copy/cut intent, never by Key.
// The Node pulls at most one result, within one bounded gesture window.
// Its richer formats come from the browser's clipboard, and only with
// the very text the focused document's gesture gave.
func (p *Page) ClipboardKey(ctx context.Context, k Key) (clip Clip, copied bool, err error) {
	command := strings.ToLower(k.Key)
	if command != "c" && command != "x" {
		return Clip{}, false, errors.New("browser: not a clipboard key")
	}
	gesture, cancel := context.WithTimeout(ctx, clipboardGestureWindow)
	defer cancel()
	if err := p.lockClipboard(gesture); err != nil {
		return Clip{}, false, ctx.Err()
	}
	if p.Call(gesture, "Page.bringToFront", nil, nil) != nil {
		p.unlockClipboard()
		return Clip{}, false, ctx.Err()
	}
	// Chrome answers before the page's processes learn that they have focus.
	// Resolve it afresh each time, leaving the lock to other gestures between.
	target, cleanup := p.clipboardTarget(gesture, true)
	for target == nil {
		cleanup()
		p.unlockClipboard()
		select {
		case <-time.After(clipboardFocusRetry):
		case <-gesture.Done():
			return Clip{}, false, ctx.Err()
		}
		if err := p.lockClipboard(gesture); err != nil {
			return Clip{}, false, ctx.Err()
		}
		target, cleanup = p.clipboardTarget(gesture, true)
	}
	defer p.unlockClipboard()
	defer func() {
		cleanup()
		if gesture.Err() != nil {
			clip, copied = Clip{}, false
			err = ctx.Err()
		}
	}()
	var main struct {
		Object struct {
			ID string `json:"objectId"`
		} `json:"object"`
	}
	if target.page.Call(gesture, "DOM.resolveNode", map[string]any{"backendNodeId": target.backend, "objectGroup": target.group}, &main) != nil || main.Object.ID == "" {
		return Clip{}, false, nil
	}
	call := func(function string, args []map[string]any, out any) error {
		var r struct {
			Result struct {
				Value json.RawMessage `json:"value"`
			} `json:"result"`
			Exception json.RawMessage `json:"exceptionDetails"`
		}
		params := map[string]any{"objectId": main.Object.ID, "functionDeclaration": function, "returnByValue": true}
		if len(args) > 0 {
			params["arguments"] = args
		}
		if err := target.page.Call(gesture, "Runtime.callFunctionOn", params, &r); err != nil {
			return err
		}
		if len(r.Exception) > 0 {
			return errors.New("browser: clipboard document changed")
		}
		return json.Unmarshal(r.Result.Value, out)
	}
	var token int64
	if call("function(){"+clipboard+";return window.__vandraClipboard.begin()}", nil, &token) != nil {
		return Clip{}, false, nil
	}
	rich := p.b.markClipboard(gesture)
	if rich != nil {
		defer rich.release()
	}
	if command == "x" {
		k.Commands = []string{"cut"}
	} else {
		k.Commands = []string{"copy"}
	}
	if p.Key(gesture, k) != nil {
		return Clip{}, false, nil
	}
	var result *struct {
		Text *string `json:"text"`
	}
	if call("function(id){return window.__vandraClipboard.take(id)}", []map[string]any{{"value": token}}, &result) != nil || result == nil || result.Text == nil {
		return Clip{}, false, nil
	}
	if len(*result.Text) > maxClipboard {
		return Clip{}, false, errors.New("browser: clipboard text exceeds 1 MiB")
	}
	clip = Clip{Text: *result.Text}
	if rich != nil {
		// Another text says the browser's clipboard holds what the gesture
		// did not give, or that the page chose its own: plain text only.
		if held, ok := rich.take(gesture); ok && held.Text == clip.Text {
			clip.HTML, clip.PNG = held.HTML, held.PNG
		}
	}
	return clip, true, nil
}
