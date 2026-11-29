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
	maxPieces     = 90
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
	t.mu.Lock()
	wanted := false
	for v := range t.viewers {
		wanted = wanted || v.video
	}
	codecs := t.codecsLocked()
	key := strings.Join(codecs, " ")
	if t.ended || !wanted || (t.streaming.on && !again && t.streaming.codecs == key) {
		t.mu.Unlock()
		return false
	}
	vp := t.viewport
	if vp.Width == 0 {
		vp = browser.DefaultViewport
	}
	w, h := int(float64(vp.Width)*vp.Scale), int(float64(vp.Height)*vp.Scale)
	rate := streamRate(w, h)
	now := time.Now()
	if t.streaming.settle != nil {
		t.streaming.settle.Stop()
	}
	t.streaming = tabStream{on: true, codecs: key, width: float64(vp.Width), height: float64(vp.Height), bitrate: rate, target: rate, changed: now, keyed: now}
	t.mu.Unlock()
	if err := t.page.Stream(ctx, w, h, rate, codecs, t.piece); err != nil {
		t.streamEnded(ctx, err)
		return false
	}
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
	s := &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Video{Video: &apppb.BrowserVideo{
		Codec: p.Codec, Key: p.Key, Timestamp: p.Timestamp,
		CodedWidth: int32(p.Width), CodedHeight: int32(p.Height),
		Width: st.width, Height: st.height, Data: p.Data,
	}}}
	behind := false
	for v := range t.viewers {
		if v.video && v.piece(s, p.Key) {
			behind = true
		}
	}
	now := time.Now()
	key, rate := false, 0
	if behind && now.Sub(st.keyed) > streamCut {
		key, st.keyed = true, now
	}
	switch {
	case behind && now.Sub(st.changed) > streamCut && st.bitrate > streamFloor:
		st.bitrate, st.changed = max(streamFloor, st.bitrate/2), now
		rate = st.bitrate
	case !behind && st.bitrate < st.target && now.Sub(st.changed) > streamRaise:
		st.bitrate, st.changed = min(st.target, st.bitrate*5/4), now
		rate = st.bitrate
	}
	t.mu.Unlock()
	if key || rate > 0 {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), browserCall)
			defer cancel()
			if rate > 0 {
				_ = t.page.StreamRate(ctx, rate)
			}
			if key {
				_ = t.page.StreamKey(ctx)
			}
		}()
	}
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
