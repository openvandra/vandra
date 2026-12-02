package app

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	browserClipboardQuery = "browser.clipboard"
	// clipboardPart bounds a part read or pasted, well within a message.
	clipboardPart = 256 << 10
	// copiedLife is how long a viewer may read what it copied.
	copiedLife = time.Minute
)

// clipboardIDs tell a viewer's copies apart.
var clipboardIDs atomic.Uint64

// copiedClip is what a viewer copied with richer formats than its text,
// for it alone to read while it views as it did then, for copiedLife.
type copiedClip struct {
	id, generation uint64
	html, png      []byte
	expiry         *time.Timer
}

// pastingClip is the paste a viewer is sending, part by part.
type pastingClip struct {
	id      uint64
	formats map[string][]byte
}

// offer keeps the richer formats of what the viewer copied, replacing what
// it copied before, if it still views in generation, and says the copy.
func (v *viewer) offer(clip browser.Clip, generation uint64) *apppb.BrowserClipboard {
	out := &apppb.BrowserClipboard{Text: clip.Text}
	if clip.HTML == "" && len(clip.PNG) == 0 {
		return out
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.viewing || v.viewingGeneration != generation {
		return out
	}
	v.dropCopied()
	c := &copiedClip{id: clipboardIDs.Add(1), generation: generation, html: []byte(clip.HTML), png: clip.PNG}
	c.expiry = time.AfterFunc(copiedLife, func() {
		v.mu.Lock()
		if v.copied == c {
			v.copied = nil
		}
		v.mu.Unlock()
	})
	v.copied = c
	out.Id, out.HtmlSize, out.PngSize = c.id, uint32(len(c.html)), uint32(len(c.png))
	return out
}

// leave forgets what the viewer copied and was pasting, as it goes: its
// copy's expiry would otherwise keep both, and the viewer, for a minute.
// It stops viewing, in a generation of its own, so a copy finished since,
// as one its query let through just before, is not kept for it again.
func (v *viewer) leave() {
	v.mu.Lock()
	v.viewing = false
	v.viewingGeneration++
	delete(v.pending, "clipboard")
	v.dropCopied()
	v.pasting = nil
	v.mu.Unlock()
}

// dropCopied forgets what the viewer copied; under its mu.
func (v *viewer) dropCopied() {
	if v.copied != nil {
		v.copied.expiry.Stop()
		v.copied = nil
	}
}

// copiedPart is part of a format of the viewer's copy id, if it may still
// read it.
func (v *viewer) copiedPart(id uint64, typ string, offset uint32) ([]byte, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	c := v.copied
	if c == nil || c.id != id || !v.viewing || v.viewingGeneration != c.generation {
		return nil, false
	}
	data := c.png
	if typ == "text/html" {
		data = c.html
	}
	start := min(int(offset), len(data))
	return data[start:min(start+clipboardPart, len(data))], true
}

// pastePart takes a part of the paste the viewer sends; with the last,
// the paste is done. A part of another paste than the one under way, or
// past a limit, ends that paste.
func (v *viewer) pastePart(p *apppb.BrowserClipboardPart) (browser.Clip, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	limit, ok := browser.ClipboardLimits[p.GetType()]
	if !ok || len(p.GetData()) > clipboardPart || (v.pasting != nil && v.pasting.id != p.GetId()) {
		v.pasting = nil
		return browser.Clip{}, false, invalid("malformed clipboard part")
	}
	if v.pasting == nil {
		v.pasting = &pastingClip{id: p.GetId(), formats: map[string][]byte{}}
	}
	f := v.pasting.formats
	if len(f[p.GetType()])+len(p.GetData()) > limit {
		v.pasting = nil
		return browser.Clip{}, false, invalid("pasted " + p.GetType() + " is too large")
	}
	f[p.GetType()] = append(f[p.GetType()], p.GetData()...)
	if !p.GetLast() {
		return browser.Clip{}, false, nil
	}
	v.pasting = nil
	return browser.Clip{Text: string(f["text/plain"]), HTML: string(f["text/html"]), PNG: f["image/png"]}, true, nil
}

// browserClipboardReader answers "browser.clipboard": a viewer reads what
// it copied, as long as it views as it did.
type browserClipboardReader struct{ bs *browsing }

func (h browserClipboardReader) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	var q apppb.BrowserClipboardRead
	if err := proto.Unmarshal(args, &q); err != nil || (q.GetType() != "text/html" && q.GetType() != "image/png") {
		return nil, invalid("malformed browser.clipboard query")
	}
	t, err := h.bs.tab(q.GetTab())
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	var viewers []*viewer
	for v := range t.viewers {
		if v.device == peer.Key {
			viewers = append(viewers, v)
		}
	}
	t.mu.Unlock()
	for _, v := range viewers {
		if data, ok := v.copiedPart(q.GetId(), q.GetType(), q.GetOffset()); ok {
			return proto.Marshal(&apppb.BrowserClipboardData{Data: data})
		}
	}
	return nil, &state.Rejection{Code: "forbidden", Message: "only the viewer that copied it may read this clipboard"}
}
