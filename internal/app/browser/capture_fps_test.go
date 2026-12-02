package browser

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A stream goes at the frames a second it is started at, and a change
// meant for the stream before it, coming late, leaves it as it is.
func TestStreamChangesReachOnlyTheirStream(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := b.NewPage(ctx, "about:blank", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	saving, err := p.Stream(ctx, 400, 300, 15, 500_000, StreamCodecs, func(Piece, error) {})
	if err != nil {
		t.Skip("pages cannot be streamed here:", err)
	}
	defer func() { _ = p.Unstream(ctx) }()
	_, page := b.capture.sessions()
	encoding := func() (fps, bitrate int) {
		t.Helper()
		var got struct{ FPS, Bitrate int }
		if err := b.evaluate(ctx, page, fmt.Sprintf(`(c => ({fps: c.fps, bitrate: c.bitrate}))(captures.get(%q))`, p.Target), &got); err != nil {
			t.Fatal(err)
		}
		return got.FPS, got.Bitrate
	}
	if fps, _ := encoding(); fps != 15 {
		t.Fatalf("started at 15 frames a second, encodes at %d", fps)
	}
	sharp, err := p.Stream(ctx, 400, 300, streamFPS, 2_000_000, StreamCodecs, func(Piece, error) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.StreamFPS(ctx, saving, 15); err != nil {
		t.Fatal(err)
	}
	if err := p.StreamRate(ctx, saving, 500_000); err != nil {
		t.Fatal(err)
	}
	if fps, bitrate := encoding(); fps != streamFPS || bitrate != 2_000_000 {
		t.Fatalf("a late change for the stream before set %d frames a second, %d bits", fps, bitrate)
	}
	b.capture.mu.Lock()
	recorded := b.capture.streams[p.Target].fps
	b.capture.mu.Unlock()
	if recorded != streamFPS {
		t.Fatalf("recorded %d frames a second", recorded)
	}
	if err := p.StreamFPS(ctx, sharp, 30); err != nil {
		t.Fatal(err)
	}
	if fps, _ := encoding(); fps != 30 {
		t.Fatalf("its own change set %d frames a second", fps)
	}
}
