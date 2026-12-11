package app

import (
	"context"
	"sync"
	"time"
)

// The calls tokens have under way are bounded: per token, and in all.
const (
	maxTokenCalls   = 256
	maxTokenStreams = 64
	maxAllCalls     = 1024
	tokenCallsFeed  = "token-calls"
)

var tokenCallRetention = struct {
	age     time.Duration
	entries int
}{age: 90 * 24 * time.Hour, entries: 10_000}

// tokenCalls counts the calls and streams each token has open, so a
// revoked token's end at once, and none takes more than its share.
type tokenCalls struct {
	mu    sync.Mutex
	open  map[string]*openCalls
	total int
}

type openCalls struct {
	calls, streams int
	cancels        map[*context.CancelFunc]struct{}
}

func newTokenCalls() *tokenCalls { return &tokenCalls{open: map[string]*openCalls{}} }

// begin counts a call of token id, or a stream with stream, which cancel
// ends; done uncounts it. It fails busy past the bounds.
func (c *tokenCalls) begin(id string, stream bool, cancel context.CancelFunc) (done func(), ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	o := c.open[id]
	if o == nil {
		o = &openCalls{cancels: map[*context.CancelFunc]struct{}{}}
	}
	if c.total >= maxAllCalls || !stream && o.calls >= maxTokenCalls || stream && o.streams >= maxTokenStreams {
		return nil, false
	}
	c.open[id] = o
	c.total++
	if stream {
		o.streams++
	} else {
		o.calls++
	}
	key := &cancel
	o.cancels[key] = struct{}{}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if _, ok := o.cancels[key]; !ok {
			return
		}
		delete(o.cancels, key)
		c.total--
		if stream {
			o.streams--
		} else {
			o.calls--
		}
		if len(o.cancels) == 0 && c.open[id] == o {
			delete(c.open, id)
		}
	}, true
}

// end cancels every call and stream token id has open.
func (c *tokenCalls) end(id string) {
	c.mu.Lock()
	var cancels []context.CancelFunc
	if o := c.open[id]; o != nil {
		for k := range o.cancels {
			cancels = append(cancels, *k)
		}
	}
	c.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}
