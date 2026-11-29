package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"
)

// A page no screen shows is captured at the stream's rate whether it
// changes or not, as the browser says nothing of its changes to the
// capture. Its screencast does say: on a session of its own, at a size
// that costs nothing to encode, each of its frames tells the capture
// page the page changed, which encodes only then.
const (
	// changeEvery bounds how often the capture page is told.
	changeEvery = 100 * time.Millisecond
	// changeSize is the screencast's frames' size, in pixels: they are
	// never looked at.
	changeSize = 16
)

// changes is the page's session its changes are told by.
type changes struct {
	session string
	// on says its screencast goes, under the page's mu.
	on bool
	// told is when the capture page was last told, in unix nanoseconds.
	told atomic.Int64
}

// watchChanges has the capture page told of the page's changes, from a
// session it opens on the page once, until Unstream.
func (p *Page) watchChanges(ctx context.Context) error {
	p.mu.Lock()
	ch := p.changes
	on := ch != nil && ch.on
	p.mu.Unlock()
	if on {
		return nil
	}
	if ch == nil {
		var s struct {
			SessionID string `json:"sessionId"`
		}
		if err := p.b.c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": p.Target, "flatten": true}, &s); err != nil {
			return err
		}
		ch = &changes{session: s.SessionID}
		p.b.mu.Lock()
		p.b.handlers[s.SessionID] = func(e Event) { p.changed(ch, e) }
		p.b.mu.Unlock()
		p.mu.Lock()
		p.changes = ch
		p.mu.Unlock()
	}
	if err := p.b.c.call(ctx, ch.session, "Page.startScreencast", map[string]any{"format": "jpeg", "quality": 0, "maxWidth": changeSize, "maxHeight": changeSize}, nil); err != nil {
		return err
	}
	p.mu.Lock()
	ch.on = true
	p.mu.Unlock()
	return nil
}

// unwatchChanges stops telling of the page's changes.
func (p *Page) unwatchChanges(ctx context.Context) error {
	p.mu.Lock()
	ch := p.changes
	on := ch != nil && ch.on
	if on {
		ch.on = false
	}
	p.mu.Unlock()
	if !on {
		return nil
	}
	return p.b.c.call(ctx, ch.session, "Page.stopScreencast", nil, nil)
}

// changed takes an event of the page's changes session, on the reading
// goroutine.
func (p *Page) changed(ch *changes, e Event) {
	if e.Method != "Page.screencastFrame" {
		return
	}
	var f struct {
		SessionID int `json:"sessionId"`
	}
	if json.Unmarshal(e.Params, &f) != nil {
		return
	}
	now := time.Now().UnixNano()
	last := ch.told.Load()
	tell := now-last >= int64(changeEvery) && ch.told.CompareAndSwap(last, now)
	// Off the reading goroutine, which the replies must reach.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ackTimeout)
		defer cancel()
		_ = p.b.c.call(ctx, ch.session, "Page.screencastFrameAck", map[string]any{"sessionId": f.SessionID}, nil)
		if !tell {
			return
		}
		c := &p.b.capture
		c.mu.Lock()
		_, streamed := c.streams[p.Target]
		page := c.page
		c.mu.Unlock()
		if streamed {
			_ = p.b.evaluate(ctx, page, fmt.Sprintf("changed(%q)", p.Target), nil)
		}
	}()
}
