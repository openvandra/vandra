package app

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/browser"
	"github.com/openvandra/vandra/internal/apppb"
)

// A stale pre-resize screencast frame or snapshot arriving before the
// viewer drains its pending slot must not overwrite the resized frame.
func TestStaleFramesDoNotOverwriteAResizedViewport(t *testing.T) {
	v := newViewer()
	tb := &tab{
		viewers: map[*viewer]struct{}{v: {}},
		shown:   map[string]*apppb.BrowserScreen{},
	}

	// Before any viewer resize, screencast frames at the default size pass through.
	tb.screencastFrame(browser.Frame{JPEG: []byte("initial"), Width: 1280, Height: 720})
	if got := v.take(); len(got) != 1 || got[0].GetFrame().GetWidth() != 1280 || got[0].GetFrame().GetHeight() != 720 {
		t.Fatalf("initial frame: %v", got)
	}

	// Resize to 320x240, deliver its snapshot, then let stale pre-resize frames race in
	// before the viewer takes the pending frame.
	tb.mu.Lock()
	tb.viewport = browser.Viewport{Width: 320, Height: 240, Scale: 1}
	tb.viewportGen = 1
	tb.mu.Unlock()

	tb.snapshotFrame(browser.Frame{JPEG: []byte("resized"), Width: 320, Height: 240}, 1)
	tb.screencastFrame(browser.Frame{JPEG: []byte("stale-cast"), Width: 1280, Height: 720})
	tb.snapshotFrame(browser.Frame{JPEG: []byte("stale-snap"), Width: 1280, Height: 720}, 0)

	got := v.take()
	if len(got) != 1 {
		t.Fatalf("took %d screens, want 1", len(got))
	}
	f := got[0].GetFrame()
	if f == nil || f.GetWidth() != 320 || f.GetHeight() != 240 || !bytes.Equal(f.GetJpeg(), []byte("resized")) {
		t.Fatalf("pending frame overwritten: %v", f)
	}
	if shown := tb.shown["frame"].GetFrame(); shown == nil || shown.GetWidth() != 320 || shown.GetHeight() != 240 {
		t.Fatalf("shown frame overwritten: %v", shown)
	}

	// A screencast frame at the resized viewport is delivered.
	tb.screencastFrame(browser.Frame{JPEG: []byte("live"), Width: 320, Height: 240})
	if got := v.take(); len(got) != 1 || !bytes.Equal(got[0].GetFrame().GetJpeg(), []byte("live")) {
		t.Fatalf("matching screencast frame dropped: %v", got)
	}

	// A snapshot on a page with a scrollbar has a narrower visual viewport and still passes for its generation.
	tb.snapshotFrame(browser.Frame{JPEG: []byte("scrollbar"), Width: 305, Height: 240}, 1)
	if got := v.take(); len(got) != 1 || got[0].GetFrame().GetWidth() != 305 {
		t.Fatalf("scrollbar snapshot dropped: %v", got)
	}

	// Oversized frames and frames after the tab ends are ignored.
	tb.screencastFrame(browser.Frame{JPEG: make([]byte, state.DefaultLimits().MaxChannelMessage), Width: 320, Height: 240})
	if got := v.take(); len(got) != 0 {
		t.Fatalf("oversized frame delivered: %d", len(got))
	}
	tb.mu.Lock()
	tb.ended = true
	tb.mu.Unlock()
	tb.screencastFrame(browser.Frame{JPEG: []byte("after-end"), Width: 320, Height: 240})
	tb.snapshotFrame(browser.Frame{JPEG: []byte("after-end"), Width: 320, Height: 240}, 1)
	if got := v.take(); len(got) != 0 {
		t.Fatalf("ended tab delivered frames: %d", len(got))
	}
}

func TestFrameFitsViewport(t *testing.T) {
	vp := browser.Viewport{Width: 321, Height: 241, Scale: 1.5}
	for _, tc := range []struct {
		name string
		f    browser.Frame
		vp   browser.Viewport
		want bool
	}{
		{"unset viewport accepts any", browser.Frame{Width: 1280, Height: 720}, browser.Viewport{}, true},
		{"exact match", browser.Frame{Width: 320, Height: 240}, browser.Viewport{Width: 320, Height: 240, Scale: 1}, true},
		{"fractional dpr rounding", browser.Frame{Width: 482.0 / 1.5, Height: 362.0 / 1.5}, vp, true},
		{"old viewport rejected", browser.Frame{Width: 1280, Height: 720}, browser.Viewport{Width: 320, Height: 240, Scale: 1}, false},
		{"one pixel off at unit scale rejected", browser.Frame{Width: 321, Height: 240}, browser.Viewport{Width: 320, Height: 240, Scale: 1}, false},
		{"zero dimensions rejected even when viewport unset", browser.Frame{Width: 0, Height: 240}, browser.Viewport{}, false},
		{"nan rejected", browser.Frame{Width: math.NaN(), Height: 240}, browser.Viewport{Width: 320, Height: 240, Scale: 1}, false},
	} {
		if got := frameFitsViewport(tc.f, tc.vp); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// When SetViewport returns an uncertain outcome (timeout/cancel), the tab
// must stop filtering against the prior viewport and must not short-circuit
// a subsequent resize back to that prior size.
func TestResizeUncertainErrorStopsFilteringAndResyncs(t *testing.T) {
	v := newViewer()
	tb := &tab{
		viewers:  map[*viewer]struct{}{v: {}},
		shown:    map[string]*apppb.BrowserScreen{},
		viewport: browser.Viewport{Width: 320, Height: 240, Scale: 1},
	}
	tb.viewportGen = 1

	err := tb.applyResize(
		context.Background(),
		browser.Viewport{Width: 800, Height: 600, Scale: 1},
		func(context.Context, browser.Viewport) error { return context.DeadlineExceeded },
		func(context.Context, uint64) { t.Fatal("snapshot called after failed SetViewport") },
	)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want DeadlineExceeded", err)
	}

	// If the browser actually applied 800x600 despite the timeout, its live
	// screencast frames must pass through instead of being dropped forever.
	tb.screencastFrame(browser.Frame{JPEG: []byte("applied-800"), Width: 800, Height: 600})
	if got := v.take(); len(got) != 1 || got[0].GetFrame().GetWidth() != 800 {
		t.Fatalf("live frame after uncertain resize: %v", got)
	}

	// Resizing back to the prior 320x240 must re-send SetViewport rather than
	// short-circuiting as unchanged, and restore filtering once confirmed.
	called := 0
	err = tb.applyResize(
		context.Background(),
		browser.Viewport{Width: 320, Height: 240, Scale: 1},
		func(_ context.Context, vp browser.Viewport) error {
			called++
			if vp != (browser.Viewport{Width: 320, Height: 240, Scale: 1}) {
				t.Fatalf("unexpected viewport %+v", vp)
			}
			return nil
		},
		func(_ context.Context, gen uint64) {
			tb.snapshotFrame(browser.Frame{JPEG: []byte("resynced-320"), Width: 320, Height: 240}, gen)
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("SetViewport called %d times, want 1", called)
	}
	tb.screencastFrame(browser.Frame{JPEG: []byte("stale-800"), Width: 800, Height: 600})
	got := v.take()
	if len(got) != 1 || got[0].GetFrame().GetWidth() != 320 || !bytes.Equal(got[0].GetFrame().GetJpeg(), []byte("resynced-320")) {
		t.Fatalf("after resync: %v", got)
	}
}

// A cancelled waiter on the resize lock returns immediately without
// invalidating the confirmed viewport of an in-progress resize.
func TestResizeWaiterCancellationDoesNotClearConfirmedViewport(t *testing.T) {
	v := newViewer()
	tb := &tab{
		viewers: map[*viewer]struct{}{v: {}},
		shown:   map[string]*apppb.BrowserScreen{},
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- tb.applyResize(
			context.Background(),
			browser.Viewport{Width: 320, Height: 240, Scale: 1},
			func(context.Context, browser.Viewport) error {
				close(entered)
				<-release
				return nil
			},
			func(_ context.Context, gen uint64) {
				tb.snapshotFrame(browser.Frame{JPEG: []byte("ok-320"), Width: 320, Height: 240}, gen)
			},
		)
	}()
	<-entered

	waitCtx, cancelWait := context.WithCancel(context.Background())
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- tb.applyResize(
			waitCtx,
			browser.Viewport{Width: 800, Height: 600, Scale: 1},
			func(context.Context, browser.Viewport) error { return errors.New("canceled waiter called SetViewport") },
			func(context.Context, uint64) {},
		)
	}()
	cancelWait()
	if err := <-waitDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want Canceled", err)
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	tb.screencastFrame(browser.Frame{JPEG: []byte("stale-1280"), Width: 1280, Height: 720})
	if got := v.take(); len(got) != 1 || got[0].GetFrame().GetWidth() != 320 {
		t.Fatalf("confirmed viewport lost: %v", got)
	}
}

// A failed follow-up resize (whether explicitly refused or uncertain) must
// not invalidate the generation of a prior successful resize's in-flight snapshot.
func TestFailedResizePreservesInFlightSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name             string
		err              error
		wantRejectStale  bool
		wantResendToPrev bool
	}{
		{"explicit browser refusal", &browser.Error{Code: -32000, Message: "refused"}, true, false},
		{"uncertain cancellation", context.Canceled, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newViewer()
			tb := &tab{
				viewers: map[*viewer]struct{}{v: {}},
				shown:   map[string]*apppb.BrowserScreen{},
			}
			inSnapshotA := make(chan struct{})
			releaseA := make(chan struct{})
			doneA := make(chan error, 1)
			go func() {
				doneA <- tb.applyResize(
					context.Background(),
					browser.Viewport{Width: 320, Height: 240, Scale: 1},
					func(context.Context, browser.Viewport) error { return nil },
					func(_ context.Context, gen uint64) {
						close(inSnapshotA)
						<-releaseA
						tb.snapshotFrame(browser.Frame{JPEG: []byte("snap-320"), Width: 320, Height: 240}, gen)
					},
				)
			}()
			<-inSnapshotA

			if err := tb.applyResize(
				context.Background(),
				browser.Viewport{Width: 800, Height: 600, Scale: 1},
				func(context.Context, browser.Viewport) error { return tc.err },
				func(context.Context, uint64) { t.Fatal("snapshot called after failed resize B") },
			); !errors.Is(err, tc.err) {
				t.Fatalf("resize B got %v, want %v", err, tc.err)
			}

			close(releaseA)
			if err := <-doneA; err != nil {
				t.Fatal(err)
			}
			got := v.take()
			if len(got) != 1 || got[0].GetFrame().GetWidth() != 320 || !bytes.Equal(got[0].GetFrame().GetJpeg(), []byte("snap-320")) {
				t.Fatalf("in-flight snapshot A lost after failed resize B: %v", got)
			}

			tb.screencastFrame(browser.Frame{JPEG: []byte("other-800"), Width: 800, Height: 600})
			got = v.take()
			if tc.wantRejectStale && len(got) != 0 {
				t.Fatalf("explicit refusal failed to keep filtering: %v", got)
			}
			if !tc.wantRejectStale && len(got) != 1 {
				t.Fatalf("uncertain error kept filtering live frames: %v", got)
			}

			resent := 0
			if err := tb.applyResize(
				context.Background(),
				browser.Viewport{Width: 320, Height: 240, Scale: 1},
				func(context.Context, browser.Viewport) error { resent++; return nil },
				func(context.Context, uint64) {},
			); err != nil {
				t.Fatal(err)
			}
			wantResend := 0
			if tc.wantResendToPrev {
				wantResend = 1
			}
			if resent != wantResend {
				t.Fatalf("SetViewport resent %d times, want %d", resent, wantResend)
			}
		})
	}
}

// A concurrent watch/cast snapshot started before SetViewport finishes must
// carry the prior generation so it cannot overwrite the resized frame if it
// finishes late.
func TestConcurrentSnapshotDuringSetViewportCannotOverwriteResizedFrame(t *testing.T) {
	v1, v2 := newViewer(), newViewer()
	tb := &tab{
		viewers: map[*viewer]struct{}{v1: {}, v2: {}},
		shown:   map[string]*apppb.BrowserScreen{},
	}
	inSetViewport := make(chan struct{})
	releaseSetViewport := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- tb.applyResize(
			context.Background(),
			browser.Viewport{Width: 320, Height: 240, Scale: 1},
			func(context.Context, browser.Viewport) error {
				close(inSetViewport)
				<-releaseSetViewport
				return nil
			},
			func(_ context.Context, gen uint64) {
				tb.snapshotFrame(browser.Frame{JPEG: []byte("resized-320"), Width: 320, Height: 240}, gen)
			},
		)
	}()
	<-inSetViewport

	// Concurrent watch/cast captures its generation before SetViewport succeeds.
	earlyGen := tb.viewportVersion()
	if earlyGen != 0 {
		t.Fatalf("generation published before SetViewport succeeded: %d", earlyGen)
	}

	close(releaseSetViewport)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// Late pre-resize snapshot arrives before viewers drain their pending slot.
	tb.snapshotFrame(browser.Frame{JPEG: []byte("late-1280"), Width: 1280, Height: 720}, earlyGen)

	for i, v := range []*viewer{v1, v2} {
		got := v.take()
		if len(got) != 1 || got[0].GetFrame().GetWidth() != 320 || !bytes.Equal(got[0].GetFrame().GetJpeg(), []byte("resized-320")) {
			t.Fatalf("viewer %d overwritten by late pre-resize snapshot: %v", i+1, got)
		}
	}
}

// When an uncertain resize clears the confirmed viewport and a live frame of
// the new size arrives before an earlier resize's in-flight snapshot finishes,
// the live frame invalidates that stale snapshot without claiming its size as
// confirmed.
func TestLiveFrameAfterUncertainResizeInvalidatesInFlightSnapshot(t *testing.T) {
	v1, v2 := newViewer(), newViewer()
	tb := &tab{
		viewers: map[*viewer]struct{}{v1: {}, v2: {}},
		shown:   map[string]*apppb.BrowserScreen{},
	}
	inSnapshotA := make(chan struct{})
	releaseA := make(chan struct{})
	doneA := make(chan error, 1)
	go func() {
		doneA <- tb.applyResize(
			context.Background(),
			browser.Viewport{Width: 320, Height: 240, Scale: 1},
			func(context.Context, browser.Viewport) error { return nil },
			func(_ context.Context, gen uint64) {
				close(inSnapshotA)
				<-releaseA
				tb.snapshotFrame(browser.Frame{JPEG: []byte("snap-320"), Width: 320, Height: 240}, gen)
			},
		)
	}()
	<-inSnapshotA

	if err := tb.applyResize(
		context.Background(),
		browser.Viewport{Width: 800, Height: 600, Scale: 1},
		func(context.Context, browser.Viewport) error { return context.Canceled },
		func(context.Context, uint64) { t.Fatal("snapshot called after failed resize B") },
	); !errors.Is(err, context.Canceled) {
		t.Fatalf("resize B got %v, want Canceled", err)
	}

	// Browser applied 800x600 and delivered a live frame before A's 320x240 snapshot returned.
	tb.screencastFrame(browser.Frame{JPEG: []byte("live-800"), Width: 800, Height: 600})

	close(releaseA)
	if err := <-doneA; err != nil {
		t.Fatal(err)
	}

	for i, v := range []*viewer{v1, v2} {
		got := v.take()
		if len(got) != 1 || got[0].GetFrame().GetWidth() != 800 || !bytes.Equal(got[0].GetFrame().GetJpeg(), []byte("live-800")) {
			t.Fatalf("viewer %d pending overwritten by stale snapshot A: %v", i+1, got)
		}
	}
	if shown := tb.shown["frame"].GetFrame(); shown == nil || shown.GetWidth() != 800 || !bytes.Equal(shown.GetJpeg(), []byte("live-800")) {
		t.Fatalf("shown overwritten by stale snapshot A: %v", shown)
	}

	// The 800x600 live frame must not be mistaken for a confirmed viewport:
	// a follow-up resize to 800x600 still sends SetViewport to resync.
	called := 0
	if err := tb.applyResize(
		context.Background(),
		browser.Viewport{Width: 800, Height: 600, Scale: 1},
		func(context.Context, browser.Viewport) error { called++; return nil },
		func(context.Context, uint64) {},
	); err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("SetViewport called %d times, want 1", called)
	}
}

// A live screencast frame matching an in-flight SetViewport target must be
// stashed (at most one) and published on success or uncertain failure without
// letting an earlier snapshot overwrite it, discarded on explicit refusal, and
// never treated as a confirmed viewport after an uncertain outcome.
func TestLiveFrameDuringInFlightSetViewport(t *testing.T) {
	refused := &browser.Error{Code: -32000, Message: "refused"}
	for _, tc := range []struct {
		name           string
		err            error
		wantWidth      float64
		wantJPEG       string
		followupVP     browser.Viewport
		wantFollowupSV int
	}{
		{
			name:           "uncertain cancellation",
			err:            context.Canceled,
			wantWidth:      800,
			wantJPEG:       "live-800-latest",
			followupVP:     browser.Viewport{Width: 800, Height: 600, Scale: 1},
			wantFollowupSV: 1,
		},
		{
			name:           "explicit browser refusal",
			err:            refused,
			wantWidth:      320,
			wantJPEG:       "snap-320",
			followupVP:     browser.Viewport{Width: 320, Height: 240, Scale: 1},
			wantFollowupSV: 0,
		},
		{
			name:           "success",
			err:            nil,
			wantWidth:      800,
			wantJPEG:       "live-800-latest",
			followupVP:     browser.Viewport{Width: 800, Height: 600, Scale: 1},
			wantFollowupSV: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v1, v2 := newViewer(), newViewer()
			tb := &tab{
				viewers: map[*viewer]struct{}{v1: {}, v2: {}},
				shown:   map[string]*apppb.BrowserScreen{},
			}
			inSnapshotA := make(chan struct{})
			releaseA := make(chan struct{})
			doneA := make(chan error, 1)
			go func() {
				doneA <- tb.applyResize(
					context.Background(),
					browser.Viewport{Width: 320, Height: 240, Scale: 1},
					func(context.Context, browser.Viewport) error { return nil },
					func(_ context.Context, gen uint64) {
						close(inSnapshotA)
						<-releaseA
						tb.snapshotFrame(browser.Frame{JPEG: []byte("snap-320"), Width: 320, Height: 240}, gen)
					},
				)
			}()
			<-inSnapshotA

			err := tb.applyResize(
				context.Background(),
				browser.Viewport{Width: 800, Height: 600, Scale: 1},
				func(context.Context, browser.Viewport) error {
					// Unrelated size is dropped; latest matching target frame is stashed, not published yet.
					tb.screencastFrame(browser.Frame{JPEG: []byte("stale-1280"), Width: 1280, Height: 720})
					tb.screencastFrame(browser.Frame{JPEG: []byte("live-800-first"), Width: 800, Height: 600})
					tb.screencastFrame(browser.Frame{JPEG: []byte("live-800-latest"), Width: 800, Height: 600})
					if len(v1.take()) != 0 || len(v2.take()) != 0 {
						return errors.New("frame published before SetViewport returned")
					}
					return tc.err
				},
				// Leave snapshot empty on success to prove the stashed frame already delivered 800x600.
				func(context.Context, uint64) {},
			)
			if !errors.Is(err, tc.err) {
				t.Fatalf("resize B got %v, want %v", err, tc.err)
			}

			tb.mu.Lock()
			leakedTarget := tb.resizingTo
			leakedFrame := tb.pendingResizeFrame
			tb.mu.Unlock()
			if leakedTarget != (browser.Viewport{}) || leakedFrame != nil {
				t.Fatalf("resize target/stash not cleared: target=%+v frame=%v", leakedTarget, leakedFrame)
			}

			close(releaseA)
			if err := <-doneA; err != nil {
				t.Fatal(err)
			}

			for i, v := range []*viewer{v1, v2} {
				got := v.take()
				if len(got) != 1 || got[0].GetFrame().GetWidth() != tc.wantWidth || !bytes.Equal(got[0].GetFrame().GetJpeg(), []byte(tc.wantJPEG)) {
					t.Fatalf("viewer %d pending = %v, want %gx %q", i+1, got, tc.wantWidth, tc.wantJPEG)
				}
			}
			if shown := tb.shown["frame"].GetFrame(); shown == nil || shown.GetWidth() != tc.wantWidth || !bytes.Equal(shown.GetJpeg(), []byte(tc.wantJPEG)) {
				t.Fatalf("shown = %v, want %gx %q", shown, tc.wantWidth, tc.wantJPEG)
			}

			called := 0
			if err := tb.applyResize(
				context.Background(),
				tc.followupVP,
				func(context.Context, browser.Viewport) error { called++; return nil },
				func(context.Context, uint64) {},
			); err != nil {
				t.Fatal(err)
			}
			if called != tc.wantFollowupSV {
				t.Fatalf("follow-up SetViewport called %d times, want %d", called, tc.wantFollowupSV)
			}
		})
	}
}
