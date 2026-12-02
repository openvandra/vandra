package browser

import (
	"context"
	"fmt"
	"time"
)

// Input keeps encoding alive independently of the change-observer screencast.
// Chromium's animated-content sampler can withhold that observer for 250ms;
// waiting for it again after the video resumes adds a second capture stall.
// The window covers that pause and the coalescing interval below.
const inputLive = 500 * time.Millisecond

func (p *Page) wakeInput() {
	c := &p.b.capture
	c.mu.Lock()
	_, streamed := c.streams[p.Target]
	page := c.page
	c.mu.Unlock()
	if !streamed {
		return
	}
	p.freshen()
	p.mu.Lock()
	if p.inputWaking || time.Since(p.inputActive) < changeEvery {
		p.mu.Unlock()
		return
	}
	p.inputActive = time.Now()
	p.inputWaking = true
	p.mu.Unlock()
	// One bounded wakeup per page, including across stream restarts. An
	// unresponsive extension cannot hold input or build an activity queue.
	go func() {
		ctx, cancel := context.WithTimeout(p.life, ackTimeout)
		defer cancel()
		_ = p.b.evaluate(ctx, page, fmt.Sprintf("changed(%q, %d)", p.Target, inputLive.Milliseconds()), nil)
		p.mu.Lock()
		p.inputWaking = false
		p.mu.Unlock()
	}()
}
