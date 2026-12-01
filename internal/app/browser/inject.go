package browser

import (
	"context"
	_ "embed"
	"encoding/json"
	"time"
)

// world is the isolated world the page's helper runs in: it shares the
// page's document, not its scripts, which cannot see it.
const world = "vandra"

// helper reports the cursor over the pointer, the caret's box and the
// select lists the page opens, which a picture of the page does not show,
// and chooses in those lists. Main frame only. What it sees waits, a few
// at most, for the Node to ask with __vandraNext, which waits for more
// if none has: the page's scripts cannot see the asking, as they could
// a binding the helper called.
var helper = `(() => {
  if (window.top !== window || window.__vandraNext) return;
  const told = [];
  let wake = null;
  const tell = (m) => {
    told.push(m);
    if (told.length > 32) told.shift();
    if (wake) wake();
  };
  // The media script's asking, from the page's own world.
  document.addEventListener("` + mediaEvent + `", (e) => {
    try {
      const m = JSON.parse(e.detail);
      if (m.t === "media" || m.t === "media-end") tell(m);
    } catch {}
  });
  document.addEventListener("vandraClipboard", (e) => {
    try {
      const m = JSON.parse(e.detail);
      if (m.t === "clipboard" && typeof m.text === "string" && m.text.length <= 1 << 20)
        tell({ t: "clipboard", text: m.text });
    } catch {}
  });
  window.__vandraNext = () => told.length ? told.splice(0) : new Promise((resolve) => {
    const done = () => { wake = null; clearTimeout(timer); resolve(told.splice(0)); };
    const timer = setTimeout(done, 20000);
    wake = done;
  });
  const editable = (el) => el && (el.isContentEditable ||
    (el.tagName === "TEXTAREA") ||
    (el.tagName === "INPUT" && !/^(button|checkbox|color|file|hidden|image|radio|range|reset|submit)$/i.test(el.type)));
` + cursorHelper + `
  let caret = "";
  const where = () => {
    const el = document.activeElement;
    let box = null;
    if (editable(el)) {
      let r = el.getBoundingClientRect();
      const sel = getSelection();
      if (el.isContentEditable && sel && sel.rangeCount) {
        const rr = sel.getRangeAt(0).getBoundingClientRect();
        if (rr.height) r = rr;
      }
      box = { x: r.x, y: r.y, w: r.width, h: Math.min(r.height, 40) };
    }
    const k = JSON.stringify(box);
    if (k !== caret) { caret = k; tell({ t: "caret", b: box }); }
  };
  for (const e of ["focusin", "focusout", "input", "scroll", "resize"]) addEventListener(e, () => setTimeout(where), true);
  document.addEventListener("selectionchange", where);
  let open = null;
  addEventListener("mousedown", (e) => {
    const el = e.target instanceof Element ? e.target.closest("select") : null;
    if (!el || el.disabled || (el.multiple && el.size !== 1) || el.size > 1 || e.button !== 0) return;
    e.preventDefault();
    el.focus();
    open = el;
    const r = el.getBoundingClientRect();
    tell({ t: "select", b: { x: r.x, y: r.y, w: r.width, h: r.height }, m: el.multiple,
      o: [...el.options].map((o) => ({ l: o.label || o.text, v: String(o.index), d: o.disabled, s: o.selected })) });
  }, true);
  window.__vandraChoose = (values) => {
    const el = open; open = null;
    if (!el || !values) return;
    const chosen = new Set(values.map(Number));
    for (const o of el.options) o.selected = chosen.has(o.index);
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.dispatchEvent(new Event("change", { bubbles: true }));
  };
})();`

//go:embed cursor.js
var cursorHelper string

// Seen is what the helper saw.
type Seen struct {
	// Kind is "cursor", "caret", "select", "media" (the page asks for a
	// microphone or camera), "media-end" (it stopped every track), or
	// "clipboard" (newly copied text).
	Kind   string
	Cursor string
	Text   string
	// Box is the caret's or the select's; nil for no caret.
	Box      *Box
	Options  []Option
	Multiple bool
	// Ask names a page's asking for media, of Audio, Video or both.
	Ask          string
	Audio, Video bool
}

type Box struct{ X, Y, Width, Height float64 }

type Option struct {
	Label, Value       string
	Disabled, Selected bool
}

// instrument has the helper run in every document the page loads, and
// in the one there now, as of a page the browser opened itself.
func (p *Page) instrument(ctx context.Context) error {
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID string `json:"id"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := p.Call(ctx, "Page.getFrameTree", nil, &tree); err != nil {
		return err
	}
	p.mu.Lock()
	p.frameID = tree.FrameTree.Frame.ID
	p.mu.Unlock()
	if err := p.Call(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": helper, "worldName": world}, nil); err != nil {
		return err
	}
	if err := p.Call(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": media}, nil); err != nil {
		return err
	}
	if err := p.Inspect(ctx, helper, nil); err != nil {
		return err
	}
	if err := p.Call(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": clipboard}, nil); err != nil {
		return err
	}
	if err := p.Evaluate(ctx, clipboard, nil); err != nil {
		return err
	}
	return p.Evaluate(ctx, media, nil)
}

// helperContext is the helper's world in the document of the page's main
// frame now: asked for by name, the same world as the helper's.
func (p *Page) helperContext(ctx context.Context) (int, error) {
	p.mu.Lock()
	frame := p.frameID
	p.mu.Unlock()
	var w struct {
		Context int `json:"executionContextId"`
	}
	err := p.Call(ctx, "Page.createIsolatedWorld", map[string]any{"frameId": frame, "worldName": world}, &w)
	return w.Context, err
}

// listen passes on what the helper sees until the page is gone. A
// document that has gone, as on loading another, ends an asking; the
// next asks the new one.
func (p *Page) listen() {
	const retry = 250 * time.Millisecond
	ask := helper + "\nwindow.__vandraNext()"
	for p.life.Err() == nil {
		var told []json.RawMessage
		if err := p.Inspect(p.life, ask, &told); err != nil {
			select {
			case <-p.life.Done():
			case <-p.b.exited:
				return
			case <-time.After(retry):
			}
			continue
		}
		for _, m := range told {
			p.told(m)
		}
	}
}

// told passes on one thing the helper saw.
func (p *Page) told(raw json.RawMessage) {
	var m struct {
		T    string `json:"t"`
		C    string `json:"c"`
		Text string `json:"text"`
		B    *struct {
			X, Y, W, H float64
		} `json:"b"`
		M  bool   `json:"m"`
		ID string `json:"id"`
		A  bool   `json:"a"`
		V  bool   `json:"v"`
		O  []struct {
			L string `json:"l"`
			V string `json:"v"`
			D bool   `json:"d"`
			S bool   `json:"s"`
		} `json:"o"`
	}
	if json.Unmarshal(raw, &m) != nil || p.seen == nil {
		return
	}
	s := Seen{Kind: m.T, Cursor: m.C, Text: m.Text, Multiple: m.M, Ask: m.ID, Audio: m.A, Video: m.V}
	if m.B != nil {
		s.Box = &Box{m.B.X, m.B.Y, m.B.W, m.B.H}
	}
	for _, o := range m.O {
		s.Options = append(s.Options, Option{o.L, o.V, o.D, o.S})
	}
	p.seen(s)
}

// Choose answers the select list the page opened last with values, the
// option indexes it gave; none cancels it.
func (p *Page) Choose(ctx context.Context, values []string) error {
	arg := "null"
	if values != nil {
		b, _ := json.Marshal(values)
		arg = string(b)
	}
	return p.Inspect(ctx, "window.__vandraChoose && window.__vandraChoose("+arg+")", nil)
}

// Selected is the text selected in the page.
func (p *Page) Selected(ctx context.Context) (string, error) {
	var s string
	err := p.Inspect(ctx, `String(getSelection() || "")`, &s)
	return s, err
}
