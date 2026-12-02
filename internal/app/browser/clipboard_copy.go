package browser

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const clipboardGestureWindow = time.Second

func (p *Page) Copy(ctx context.Context) (string, error) {
	text, _, err := p.ClipboardKey(ctx, Key{Type: "rawKeyDown", Key: "c", Code: "KeyC", KeyCode: 67})
	return text, err
}

// ClipboardKey is called only for a viewer's copy/cut intent, never by Key.
// The Node pulls at most one result, within one bounded gesture window.
func (p *Page) ClipboardKey(ctx context.Context, k Key) (text string, copied bool, err error) {
	command := strings.ToLower(k.Key)
	if command != "c" && command != "x" {
		return "", false, errors.New("browser: not a clipboard key")
	}
	gesture, cancel := context.WithTimeout(ctx, clipboardGestureWindow)
	defer cancel()
	if err := p.lockClipboard(gesture); err != nil {
		return "", false, ctx.Err()
	}
	defer p.unlockClipboard()
	if p.Call(gesture, "Page.bringToFront", nil, nil) != nil {
		return "", false, ctx.Err()
	}
	target, cleanup := p.clipboardTarget(gesture, true)
	defer func() {
		cleanup()
		if gesture.Err() != nil {
			text, copied = "", false
			err = ctx.Err()
		}
	}()
	if target == nil {
		return "", false, nil
	}
	var main struct {
		Object struct {
			ID string `json:"objectId"`
		} `json:"object"`
	}
	if target.page.Call(gesture, "DOM.resolveNode", map[string]any{"backendNodeId": target.backend, "objectGroup": target.group}, &main) != nil || main.Object.ID == "" {
		return "", false, nil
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
		return "", false, nil
	}
	if command == "x" {
		k.Commands = []string{"cut"}
	} else {
		k.Commands = []string{"copy"}
	}
	if p.Key(gesture, k) != nil {
		return "", false, nil
	}
	var result *struct {
		Text *string `json:"text"`
	}
	if call("function(id){return window.__vandraClipboard.take(id)}", []map[string]any{{"value": token}}, &result) != nil || result == nil || result.Text == nil {
		return "", false, nil
	}
	if len(*result.Text) > maxClipboard {
		return "", false, errors.New("browser: clipboard text exceeds 1 MiB")
	}
	return *result.Text, true, nil
}
