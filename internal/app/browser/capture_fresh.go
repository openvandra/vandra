package browser

import (
	"context"
	"time"
)

// Chromium's capture sampler can lock onto a small animation's region and,
// once that animation stops, reject a paint elsewhere for ~290ms; its own
// refresh requests go through the same gate. A viewport screenshot after
// input makes the capture take a fresh frame at once; its picture is
// discarded. One also lets later paints through, so a burst needs few.
const (
	// freshGrace lets the page paint what the input caused first.
	freshGrace = 80 * time.Millisecond
	// freshEvery bounds the requests during drags and typing bursts: one
	// costs up to ~230ms of the browser's time at 3840x2160.
	freshEvery = 250 * time.Millisecond
	// freshPixels is the largest picture, in device pixels, one is asked
	// for: past it, the screenshot costs the renderer more than it saves.
	freshPixels = 1920 * 1080
	// freshFlowing says pieces come: one within two frames' time.
	freshFlowing = 2 * time.Second / streamFPS
)

// freshShot is the cheapest screenshot that does it. From the surface, the
// capture receives one blank frame per screenshot, a visible flash; a clip
// resizes the page's widget. The lowest quality is cheapest to encode.
var freshShot = map[string]any{"format": "jpeg", "quality": 0, "fromSurface": false}

// freshFrames is a page's pending fresh-frame requests, under the page's mu.
type freshFrames struct {
	running bool
	// first is the earliest input no request has covered yet; shot is
	// when the last request was made.
	first, shot time.Time
}

// next is when the next request is due, if one is.
func (f *freshFrames) next() (time.Time, bool) {
	if f.first.IsZero() {
		return time.Time{}, false
	}
	at := f.first.Add(freshGrace)
	if gap := f.shot.Add(freshEvery); at.Before(gap) {
		at = gap
	}
	return at, true
}

// freshen notes an input on a streamed page and has one goroutine per page
// request fresh frames for it. It never waits.
func (p *Page) freshen() {
	now := time.Now()
	p.mu.Lock()
	f := &p.fresh
	if f.first.IsZero() {
		f.first = now
	}
	if f.running {
		p.mu.Unlock()
		return
	}
	f.running = true
	p.mu.Unlock()
	go p.requestFresh()
}

// requestFresh makes the page's due requests, one at a time, until none
// is due or the page is gone.
func (p *Page) requestFresh() {
	for {
		p.mu.Lock()
		at, due := p.fresh.next()
		if !due || p.life.Err() != nil {
			p.fresh = freshFrames{}
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()
		select {
		case <-time.After(time.Until(at)):
		case <-p.life.Done():
			continue
		}
		p.mu.Lock()
		p.fresh.first, p.fresh.shot = time.Time{}, time.Now()
		p.mu.Unlock()
		if !p.needsFresh() {
			continue
		}
		ctx, cancel := context.WithTimeout(p.life, ackTimeout)
		_ = p.Call(ctx, "Page.captureScreenshot", freshShot, nil)
		cancel()
	}
}

// needsFresh says a fresh frame is to be asked for: not while the stream's
// pieces come, nor at a size where one costs more than the stall it ends.
// A piece since the input alone does not say: the frame of the animation
// stopping comes at once, the paint after it is the one withheld.
func (p *Page) needsFresh() bool {
	c := &p.b.capture
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.streams[p.Target]
	return ok && s.width*s.height <= freshPixels && time.Since(s.at) > freshFlowing
}
