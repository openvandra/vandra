package browser

import (
	"context"
	"encoding/json"
)

// Modifier bits, as the DevTools protocol numbers them.
const (
	Alt   = 1
	Ctrl  = 2
	Meta  = 4
	Shift = 8
)

// Mouse is a pointer event at a point of the viewport, in CSS pixels.
type Mouse struct {
	// Type is "mousePressed", "mouseReleased", "mouseMoved" or "mouseWheel".
	Type      string  `json:"type"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Button    string  `json:"button,omitempty"`
	Buttons   int     `json:"buttons,omitempty"`
	Modifiers int     `json:"modifiers,omitempty"`
	Clicks    int     `json:"clickCount,omitempty"`
	DeltaX    float64 `json:"deltaX,omitempty"`
	DeltaY    float64 `json:"deltaY,omitempty"`
}

// Key is a key event.
type Key struct {
	// Type is "keyDown", "keyUp", "rawKeyDown" or "char".
	Type      string `json:"type"`
	Key       string `json:"key,omitempty"`
	Code      string `json:"code,omitempty"`
	KeyCode   int    `json:"windowsVirtualKeyCode,omitempty"`
	Modifiers int    `json:"modifiers,omitempty"`
	Text      string `json:"text,omitempty"`
	Repeat    bool   `json:"autoRepeat,omitempty"`
	// Commands are the editing commands the key is a shortcut for, which
	// a browser's own window would run.
	Commands []string `json:"commands,omitempty"`
}

// Mouse passes a pointer event to the page. A move says only the buttons
// held, as a viewer's does; the page is told the one a drag is of.
func (p *Page) Mouse(ctx context.Context, m Mouse) error {
	if m.Type == "mouseMoved" && (m.Button == "" || m.Button == "none") {
		m.Button = held(m.Buttons)
	}
	p.mu.Lock()
	p.at.X, p.at.Y = m.X, m.Y
	drag, entered := p.drag, p.dragEntered
	p.dragEntered = drag != nil
	if drag != nil && m.Type != "mouseMoved" {
		p.drag, p.dragEntered = nil, false
	}
	p.mu.Unlock()
	if drag == nil {
		return p.dispatchMouse(ctx, m)
	}
	// What the page lets be dragged is carried here, as the browser's
	// own window would: it has none to carry it.
	over := map[string]any{"type": "dragOver", "x": m.X, "y": m.Y, "data": drag, "modifiers": m.Modifiers}
	switch m.Type {
	case "mouseMoved":
		if !entered {
			over["type"] = "dragEnter"
			if err := p.sendInput(ctx, "Input.dispatchDragEvent", over); err != nil {
				return err
			}
			over["type"] = "dragOver"
		}
		return p.sendInput(ctx, "Input.dispatchDragEvent", over)
	case "mouseReleased":
		over["type"] = "drop"
		if err := p.sendInput(ctx, "Input.dispatchDragEvent", over); err != nil {
			return err
		}
	default:
		over["type"] = "dragCancel"
		_ = p.sendInput(ctx, "Input.dispatchDragEvent", over)
	}
	return p.dispatchMouse(ctx, m)
}

func (p *Page) dispatchMouse(ctx context.Context, m Mouse) error {
	if m.Type == "mouseWheel" {
		// CDP requires both deltas, including a zero on the other axis.
		return p.sendInput(ctx, "Input.dispatchMouseEvent", struct {
			Mouse
			DeltaX float64 `json:"deltaX"`
			DeltaY float64 `json:"deltaY"`
		}{m, m.DeltaX, m.DeltaY})
	}
	return p.sendInput(ctx, "Input.dispatchMouseEvent", m)
}

// held is the button a drag with buttons held is of, or "none".
func held(buttons int) string {
	switch {
	case buttons&1 != 0:
		return "left"
	case buttons&2 != 0:
		return "right"
	case buttons&4 != 0:
		return "middle"
	}
	return "none"
}

// dragged keeps what a drag the page began carries, from the event the
// browser tells of it by, on the reading goroutine.
func (p *Page) dragged(e Event) {
	var d struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(e.Params, &d) != nil || len(d.Data) == 0 {
		return
	}
	p.mu.Lock()
	p.drag, p.dragEntered = d.Data, false
	p.mu.Unlock()
}

func (p *Page) Key(ctx context.Context, k Key) error {
	return p.sendInput(ctx, "Input.dispatchKeyEvent", k)
}

// Insert types text as committed input, as an input method does.
func (p *Page) Insert(ctx context.Context, text string) error {
	return p.sendInput(ctx, "Input.insertText", map[string]any{"text": text})
}

// Compose shows text being composed by an input method, with the
// selection within it.
func (p *Page) Compose(ctx context.Context, text string, start, end int) error {
	return p.sendInput(ctx, "Input.imeSetComposition", map[string]any{"text": text, "selectionStart": start, "selectionEnd": end})
}

// Dispatch before waking capture: an isolated input never waits for the encoder.
func (p *Page) sendInput(ctx context.Context, method string, params any) error {
	if err := p.Call(ctx, method, params, nil); err != nil {
		return err
	}
	p.wakeInput()
	return nil
}
