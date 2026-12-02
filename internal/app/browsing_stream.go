package app

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// maxPieces and maxPiecesSize bound the video a viewer has not taken:
	// past them it is behind, and waits for a key piece.
	maxPieces     = 6
	maxPiecesSize = 4 << 20
	// streamFloor is the least bits a second a stream is cut to while
	// viewers fall behind.
	streamFloor = 300_000
	// streamRaise is how long a stream goes with nobody behind before it
	// aims higher again, and streamCut how often it is cut at most.
	streamRaise = 5 * time.Second
	streamCut   = time.Second
	// streamSettle is how long a page's size holds before its stream is
	// started again at it, as a panel being dragged resizes it often.
	streamSettle = 300 * time.Millisecond
	// maxHold bounds how long a stream stays stepped down after its
	// encoder was slow.
	maxHold = 2 * time.Minute
)

// streamRate is the bits a second a stream of w by h device pixels aims
// at, at most.
func streamRate(w, h int) int {
	return min(max(w*h*2, 1_000_000), 6_000_000)
}

// tabStream is a page's video while a viewer takes it, under the tab's mu.
type tabStream struct {
	on bool
	// width and height are the viewport's, in CSS pixels, it began at.
	width, height float64
	// codecs are those it was started in, the first it could.
	codecs string
	// bitrate is what it aims at now, target at most.
	bitrate, target int
	// quality is the picture it goes at, stepped down step times, at fps
	// frames a second.
	quality apppb.BrowserQuality
	step    int
	fps     int
	// hold is how long it stays stepped down after its encoder was slow.
	hold time.Duration
	// gen tells it from the streams before it; id is the browser's, once
	// started: its changes name it, so none reaches a stream started since.
	gen uint64
	id  int64
	// changed is when its bitrate last changed, keyed when a key piece
	// was last asked for.
	changed, keyed time.Time
	// settle starts it again once the page's size holds.
	settle *time.Timer
}

// streamable are those of codecs pages are streamed in, the one
// preferred first: a client that decodes none takes frames.
func streamable(codecs []string) []string {
	var out []string
	for _, c := range browser.StreamCodecs {
		if slices.Contains(codecs, c) {
			out = append(out, c)
		}
	}
	return out
}

// codecsLocked are the codecs every viewer that takes video decodes.
func (t *tab) codecsLocked() []string {
	var out []string
	first := true
	for v := range t.viewers {
		if !v.video {
			continue
		}
		if first {
			out, first = slices.Clone(v.codecs), false
			continue
		}
		out = slices.DeleteFunc(out, func(c string) bool { return !slices.Contains(v.codecs, c) })
	}
	return out
}

// piece queues a piece of the page's video, saying whether v is behind:
// it then waits for a key piece.
func (v *viewer) piece(s *apppb.BrowserScreen, key bool) (behind bool) {
	size := len(s.GetVideo().GetData())
	v.mu.Lock()
	if key {
		// Decoding starts again from it: what waits before it is of no use.
		v.pieces, v.piecesSize, v.keyed = v.pieces[:0], 0, true
	}
	if !v.keyed {
		v.mu.Unlock()
		return false
	}
	if len(v.pieces) >= maxPieces || v.piecesSize+size > maxPiecesSize {
		v.pieces, v.piecesSize, v.keyed = nil, 0, false
		v.mu.Unlock()
		return true
	}
	v.pieces = append(v.pieces, s)
	v.piecesSize += size
	v.mu.Unlock()
	select {
	case v.wake <- struct{}{}:
	default:
	}
	return false
}

// stream streams the page to its viewers that take video, if it is not
// already in a codec they all decode, or again, at the page's size now.
// Those fall back to frames if it cannot. It says whether it started one.
func (t *tab) stream(ctx context.Context, again bool) bool {
	t.starting.Lock()
	defer t.starting.Unlock()
	t.mu.Lock()
	wanted := false
	for v := range t.viewers {
		wanted = wanted || v.video
	}
	quality := t.qualityLocked()
	codecs := codecsFor(quality, t.codecsLocked())
	key := strings.Join(codecs, " ")
	if t.ended || !wanted || (t.streaming.on && !again && t.streaming.codecs == key && t.streaming.quality == quality) {
		t.mu.Unlock()
		return false
	}
	vp := t.viewport
	if vp.Width == 0 {
		vp = browser.DefaultViewport
	}
	// Started again at the same quality, as on a resize, it keeps its step
	// and hold.
	step, hold := 0, time.Duration(0)
	if t.streaming.on && t.streaming.quality == quality {
		step, hold = t.streaming.step, t.streaming.hold
	}
	p := plan(quality, step, vp)
	now := time.Now()
	if t.streaming.settle != nil {
		t.streaming.settle.Stop()
	}
	t.streamGen++
	gen := t.streamGen
	t.streaming = tabStream{on: true, codecs: key, width: float64(vp.Width), height: float64(vp.Height), bitrate: p.rate, target: p.rate, changed: now, keyed: now, quality: quality, step: step, fps: p.fps, hold: hold, gen: gen}
	t.mu.Unlock()
	// Its frames a second go with its start: a change made apart could
	// come after a stream started since.
	id, err := t.page.Stream(ctx, p.width, p.height, p.fps, p.rate, codecs, t.piece)
	if err != nil {
		t.streamEnded(ctx, err)
		return false
	}
	t.mu.Lock()
	if t.streaming.gen == gen {
		t.streaming.id = id
	}
	t.mu.Unlock()
	return true
}

// restream starts the stream again once the page's size holds.
func (t *tab) restream() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.streaming.on {
		return
	}
	if t.streaming.settle != nil {
		t.streaming.settle.Stop()
	}
	t.streaming.settle = time.AfterFunc(streamSettle, func() {
		ctx, cancel := context.WithTimeout(context.Background(), browserCall)
		defer cancel()
		t.stream(ctx, true)
	})
}

// unstream stops the stream once no viewer takes video.
func (t *tab) unstream(ctx context.Context) {
	t.starting.Lock()
	defer t.starting.Unlock()
	t.mu.Lock()
	wanted := false
	for v := range t.viewers {
		wanted = wanted || v.video
	}
	stop := t.streaming.on && !wanted
	if stop {
		if t.streaming.settle != nil {
			t.streaming.settle.Stop()
		}
		t.streaming = tabStream{}
	}
	t.mu.Unlock()
	if stop {
		_ = t.page.Unstream(ctx)
	}
}

// piece passes a piece of the page's video to its viewers, on the
// browser's reading goroutine: one that falls behind has the stream send
// a key piece, and aim lower for a while.
func (t *tab) piece(p browser.Piece, err error) {
	if err != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), browserCall)
			defer cancel()
			t.streamEnded(ctx, err)
		}()
		return
	}
	t.mu.Lock()
	st := &t.streaming
	if !st.on {
		t.mu.Unlock()
		return
	}
	if p.Slow {
		var change streamChange
		if st.id != 0 {
			change = st.adapt(streamSignal{slow: true}, t.viewport, time.Now())
		}
		id := st.id
		t.mu.Unlock()
		t.change(id, change, false)
		return
	}
	s := &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Video{Video: &apppb.BrowserVideo{
		Codec: p.Codec, Key: p.Key, Timestamp: p.Timestamp,
		CodedWidth: int32(p.Width), CodedHeight: int32(p.Height),
		Width: st.width, Height: st.height, Data: p.Data,
	}}}
	behind, pressed := false, false
	for v := range t.viewers {
		if !v.video {
			continue
		}
		if v.piece(s, p.Key) {
			behind = true
		}
		pressed = pressed || v.queued() >= maxPieces/2
	}
	now := time.Now()
	key := behind
	if key {
		st.keyed = now
	}
	// Until its start is known, it is not adapted: a change could not name
	// it.
	var change streamChange
	if st.id != 0 {
		change = st.adapt(streamSignal{behind: behind, pressed: pressed}, t.viewport, now)
	}
	id := st.id
	t.mu.Unlock()
	t.change(id, change, key)
}

// change does what adapting stream id asked, and sends a key piece if
// key, off the browser's reading goroutine.
func (t *tab) change(id int64, change streamChange, key bool) {
	if key || change != (streamChange{}) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), browserCall)
			defer cancel()
			if change.restream {
				t.stream(ctx, true)
				return
			}
			if change.fps > 0 {
				_ = t.page.StreamFPS(ctx, id, change.fps)
			}
			if change.rate > 0 {
				_ = t.page.StreamRate(ctx, id, change.rate)
			}
			if key {
				_ = t.page.StreamKey(ctx)
			}
		}()
	}
}

// streamChange is what adapting a stream asks of it: to go at fps or at
// rate, or to start again at its picture's size.
type streamChange struct {
	fps, rate int
	restream  bool
}

// streamSignal is how a stream keeps up: a viewer behind, or with half
// its queue full; or its encoder slow, putting out fewer than half its
// frames for a second while the page changed.
type streamSignal struct {
	behind, pressed, slow bool
}

// adapt has the stream follow how its viewers and its encoder keep up.
// An encoder slow at a screen's pixels, as a machine's H.264 dropping
// frames to stay within its bits at 4K, has Auto go at CSS pixels at
// once. A viewer behind, or with half its queue full, steps Auto down or
// cuts the bits. Nobody so for a while, the bits go up first, then the
// steps; after the encoder's step, only once a hold that doubles each
// time is over, as the screen's pixels may well slow it again.
func (st *tabStream) adapt(sig streamSignal, vp browser.Viewport, now time.Time) streamChange {
	if vp.Width == 0 {
		vp = browser.DefaultViewport
	}
	behind, pressed := sig.behind, sig.pressed
	switch {
	case sig.slow:
		if st.quality != auto || st.step >= stepCSS || steps(vp) < stepCSS || now.Sub(st.changed) <= streamCut {
			return streamChange{}
		}
		st.hold = min(max(2*st.hold, streamRaise), maxHold)
		return st.stepTo(stepCSS, vp, now)
	case (behind || pressed) && now.Sub(st.changed) > streamCut:
		if st.quality == auto && st.step < steps(vp) {
			return st.stepTo(st.step+1, vp, now)
		}
		if behind && st.bitrate > streamFloor {
			st.bitrate, st.changed = max(streamFloor, st.bitrate/2), now
			return streamChange{rate: st.bitrate}
		}
	case !behind && !pressed && now.Sub(st.changed) > streamRaise:
		if st.bitrate < st.target {
			st.bitrate, st.changed = min(st.target, st.bitrate*5/4), now
			return streamChange{rate: st.bitrate}
		}
		if st.step > 0 && now.Sub(st.changed) > st.hold {
			return st.stepTo(st.step-1, vp, now)
		}
	}
	return streamChange{}
}

// stepTo steps Auto to step: its frames a second change in place, its
// size by starting again.
func (st *tabStream) stepTo(step int, vp browser.Viewport, now time.Time) streamChange {
	was, next := plan(st.quality, st.step, vp), plan(st.quality, step, vp)
	st.step, st.changed = step, now
	if next.width != was.width || next.height != was.height {
		return streamChange{restream: true}
	}
	st.fps, st.target, st.bitrate = next.fps, next.rate, min(st.bitrate, next.rate)
	return streamChange{fps: next.fps, rate: st.bitrate}
}

// queued is how many pieces wait for the viewer.
func (v *viewer) queued() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.pieces)
}

// streamKey has the stream send a key piece, for a viewer joining it.
func (t *tab) streamKey(ctx context.Context) {
	t.mu.Lock()
	on := t.streaming.on
	if on {
		t.streaming.keyed = time.Now()
	}
	t.mu.Unlock()
	if on {
		_ = t.page.StreamKey(ctx)
	}
}

// streamEnded falls back to frames for the viewers that took video, as
// the stream ended other than by being stopped.
func (t *tab) streamEnded(ctx context.Context, err error) {
	t.mu.Lock()
	if t.ended || !t.streaming.on {
		t.mu.Unlock()
		return
	}
	if t.streaming.settle != nil {
		t.streaming.settle.Stop()
	}
	t.streaming = tabStream{}
	for v := range t.viewers {
		v.video = false
		v.mu.Lock()
		v.pieces, v.piecesSize, v.keyed = nil, 0, false
		v.mu.Unlock()
	}
	t.mu.Unlock()
	slog.Warn("browser: a page is shown in frames, as it cannot be streamed", "err", err)
	_ = t.cast(ctx)
}
