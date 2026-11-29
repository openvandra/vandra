package browser

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// maxOutline bounds an outline of a page, in bytes.
const maxOutline = 96 << 10

// skipped are roles an outline leaves out, keeping their children.
var skipped = map[string]bool{"generic": true, "none": true, "presentation": true, "InlineTextBox": true, "LineBreak": true}

// acted are roles an agent acts on, which an outline numbers.
var acted = map[string]bool{
	"button": true, "link": true, "textbox": true, "searchbox": true, "combobox": true, "checkbox": true,
	"radio": true, "switch": true, "tab": true, "menuitem": true, "option": true, "slider": true,
	"spinbutton": true, "listbox": true, "menuitemcheckbox": true, "menuitemradio": true, "treeitem": true,
}

// Outline is the page as its accessibility tree reads, one element a line,
// indented by depth; those an agent acts on are numbered "[e12]", for
// Click and Type.
func (p *Page) Outline(ctx context.Context) (string, error) {
	var tree struct {
		Nodes []struct {
			NodeID  string `json:"nodeId"`
			Ignored bool   `json:"ignored"`
			Role    *struct {
				Value string `json:"value"`
			} `json:"role"`
			Name *struct {
				Value string `json:"value"`
			} `json:"name"`
			Value *struct {
				Value any `json:"value"`
			} `json:"value"`
			ChildIDs []string `json:"childIds"`
			Backend  int      `json:"backendDOMNodeId"`
			ParentID string   `json:"parentId"`
		} `json:"nodes"`
	}
	if err := p.Call(ctx, "Accessibility.getFullAXTree", nil, &tree); err != nil {
		return "", err
	}
	byID := map[string]int{}
	for i, n := range tree.Nodes {
		byID[n.NodeID] = i
	}
	var b strings.Builder
	var walk func(id string, depth int)
	walk = func(id string, depth int) {
		i, ok := byID[id]
		if !ok || b.Len() > maxOutline {
			return
		}
		n := tree.Nodes[i]
		role, name := "", ""
		if n.Role != nil {
			role = n.Role.Value
		}
		if n.Name != nil {
			name = strings.Join(strings.Fields(n.Name.Value), " ")
		}
		shown := !n.Ignored && !skipped[role] && (name != "" || acted[role]) && role != "StaticText" || role == "StaticText" && name != ""
		next := depth
		if shown {
			b.WriteString(strings.Repeat("  ", depth))
			if acted[role] && n.Backend != 0 {
				fmt.Fprintf(&b, "[e%d] ", n.Backend)
			}
			if role == "StaticText" {
				role = "text"
			}
			b.WriteString(role)
			if name != "" {
				b.WriteString(" " + strconv.Quote(truncate(name, 200)))
			}
			if n.Value != nil {
				if v := fmt.Sprint(n.Value.Value); v != "" {
					b.WriteString(" = " + strconv.Quote(truncate(v, 200)))
				}
			}
			b.WriteByte('\n')
			next++
		}
		for _, c := range n.ChildIDs {
			walk(c, next)
		}
	}
	for _, n := range tree.Nodes {
		if n.ParentID == "" {
			walk(n.NodeID, 0)
		}
	}
	out := b.String()
	if len(out) > maxOutline {
		out = truncate(out, maxOutline) + "\n…"
	}
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xc0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}

// ParseRef reads an outline's number, as "e12".
func ParseRef(ref string) (int, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(strings.Trim(ref, "[] "), "e"))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("browser: %q is not an element of the outline", ref)
	}
	return n, nil
}

// Locate scrolls element ref into view and returns its box.
func (p *Page) Locate(ctx context.Context, ref int) (Box, error) {
	_ = p.Call(ctx, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": ref}, nil)
	var m struct {
		Model struct {
			Content []float64 `json:"content"`
		} `json:"model"`
	}
	if err := p.Call(ctx, "DOM.getBoxModel", map[string]any{"backendNodeId": ref}, &m); err != nil {
		return Box{}, fmt.Errorf("browser: element e%d is not on the page: %w", ref, err)
	}
	q := m.Model.Content
	if len(q) < 8 {
		return Box{}, fmt.Errorf("browser: element e%d has no box", ref)
	}
	x0, y0, x1, y1 := q[0], q[1], q[0], q[1]
	for i := 0; i+1 < len(q); i += 2 {
		x0, x1 = min(x0, q[i]), max(x1, q[i])
		y0, y1 = min(y0, q[i+1]), max(y1, q[i+1])
	}
	return Box{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}, nil
}

// Click clicks within box as a person would: the pointer moves there
// along a curve, to a point near its middle, and the button is held a
// moment.
func (p *Page) Click(ctx context.Context, box Box) error {
	x := box.X + box.Width*(0.5+(rand.Float64()-0.5)*0.4)
	y := box.Y + box.Height*(0.5+(rand.Float64()-0.5)*0.4)
	if err := p.moveTo(ctx, x, y); err != nil {
		return err
	}
	if err := p.Mouse(ctx, Mouse{Type: "mousePressed", X: x, Y: y, Button: "left", Buttons: 1, Clicks: 1}); err != nil {
		return err
	}
	if err := pause(ctx, 50, 130); err != nil {
		return err
	}
	return p.Mouse(ctx, Mouse{Type: "mouseReleased", X: x, Y: y, Button: "left", Clicks: 1})
}

// moveTo moves the pointer from where it was to x, y along a gentle
// curve, quicker in the middle.
func (p *Page) moveTo(ctx context.Context, x, y float64) error {
	p.mu.Lock()
	from := p.at
	p.mu.Unlock()
	dx, dy := x-from.X, y-from.Y
	steps := int(min(max(math.Hypot(dx, dy)/25, 4), 30))
	bend := (rand.Float64() - 0.5) * 0.3
	for i := 1; i <= steps; i++ {
		f := float64(i) / float64(steps)
		f = f * f * (3 - 2*f)
		arc := math.Sin(f*math.Pi) * bend
		if err := p.Mouse(ctx, Mouse{Type: "mouseMoved", X: from.X + dx*f - dy*arc, Y: from.Y + dy*f + dx*arc}); err != nil {
			return err
		}
		if err := pause(ctx, 8, 18); err != nil {
			return err
		}
	}
	return nil
}

// pause waits between least and most milliseconds.
func pause(ctx context.Context, least, most int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Duration(least+rand.IntN(most-least+1)) * time.Millisecond):
		return nil
	}
}

// Focus gives element ref the keyboard's focus.
func (p *Page) Focus(ctx context.Context, ref int) error {
	return p.Call(ctx, "DOM.focus", map[string]any{"backendNodeId": ref}, nil)
}

// Enter presses the Enter key.
func (p *Page) Enter(ctx context.Context) error {
	return p.press(ctx, Key{Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"})
}

// press presses k and lets it go.
func (p *Page) press(ctx context.Context, k Key) error {
	k.Type = "keyDown"
	if k.Text == "" {
		k.Type = "rawKeyDown"
	}
	if err := p.Key(ctx, k); err != nil {
		return err
	}
	if err := pause(ctx, 20, 60); err != nil {
		return err
	}
	return p.Key(ctx, Key{Type: "keyUp", Key: k.Key, Code: k.Code, KeyCode: k.KeyCode, Modifiers: k.Modifiers})
}

// SelectAll selects the text of the element with the focus, so typing
// replaces it, with the keys a person would press.
func (p *Page) SelectAll(ctx context.Context) error {
	shortcut := Ctrl
	if runtime.GOOS == "darwin" {
		shortcut = Meta
	}
	return p.press(ctx, Key{Key: "a", Code: "KeyA", KeyCode: 'A', Modifiers: shortcut, Commands: []string{"selectAll"}})
}

// typedKeys bounds the characters Type presses one by one; the rest go
// in at once, as pasted.
const typedKeys = 200

// Type types text into the element with the focus a key at a time, as a
// person would; what no key on a US keyboard gives goes in as an input
// method gives it.
func (p *Page) Type(ctx context.Context, text string) error {
	runes := []rune(text)
	for i, r := range runes {
		if i == typedKeys {
			return p.Insert(ctx, string(runes[i:]))
		}
		var err error
		if k, ok := keyOf(r); ok {
			err = p.press(ctx, k)
		} else {
			err = p.Insert(ctx, string(r))
		}
		if err != nil {
			return err
		}
		if err := pause(ctx, 30, 110); err != nil {
			return err
		}
	}
	return nil
}

// shifted are the US keyboard's characters typed with Shift, by the key
// that gives them.
var shifted = map[rune]rune{'!': '1', '@': '2', '#': '3', '$': '4', '%': '5', '^': '6', '&': '7', '*': '8', '(': '9', ')': '0',
	'_': '-', '+': '=', '{': '[', '}': ']', '|': '\\', ':': ';', '"': '\'', '<': ',', '>': '.', '?': '/', '~': '`'}

// codes are the US keyboard's punctuation keys.
var codes = map[rune]struct {
	code    string
	keyCode int
}{'-': {"Minus", 189}, '=': {"Equal", 187}, '[': {"BracketLeft", 219}, ']': {"BracketRight", 221}, '\\': {"Backslash", 220},
	';': {"Semicolon", 186}, '\'': {"Quote", 222}, ',': {"Comma", 188}, '.': {"Period", 190}, '/': {"Slash", 191}, '`': {"Backquote", 192}}

// keyOf is the key of a US keyboard that types r.
func keyOf(r rune) (Key, bool) {
	k := Key{Key: string(r), Text: string(r)}
	base := r
	if b, ok := shifted[r]; ok {
		base, k.Modifiers = b, Shift
	}
	switch {
	case r == '\n':
		return Key{Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"}, true
	case r == ' ':
		k.Code, k.KeyCode = "Space", 32
	case r >= 'a' && r <= 'z':
		k.Code, k.KeyCode = "Key"+strings.ToUpper(string(r)), int(r-'a'+'A')
	case r >= 'A' && r <= 'Z':
		k.Code, k.KeyCode, k.Modifiers = "Key"+string(r), int(r), Shift
	case base >= '0' && base <= '9':
		k.Code, k.KeyCode = "Digit"+string(base), int(base)
	default:
		c, ok := codes[base]
		if !ok {
			return Key{}, false
		}
		k.Code, k.KeyCode = c.code, c.keyCode
	}
	return k, true
}

// Settle waits, up to wait, for the page to finish loading.
func (p *Page) Settle(ctx context.Context, wait time.Duration) {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		var state string
		if p.Inspect(ctx, "document.readyState", &state) == nil && state == "complete" {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}
