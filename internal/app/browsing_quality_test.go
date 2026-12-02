package app

import (
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func TestBrowserQualityIsTheMostFrugalOfThoseLooking(t *testing.T) {
	looking := func(q apppb.BrowserQuality, viewing bool) *viewer {
		v := newViewer()
		v.video, v.quality = true, q
		v.setViewing(viewing)
		return v
	}
	for _, c := range []struct {
		name    string
		viewers []*viewer
		want    apppb.BrowserQuality
	}{
		{"none said", []*viewer{looking(apppb.BrowserQuality_BROWSER_QUALITY_UNSPECIFIED, true)}, auto},
		{"saving data wins", []*viewer{looking(sharp, true), looking(saveData, true), looking(auto, true)}, saveData},
		{"one not looking does not count", []*viewer{looking(sharp, true), looking(saveData, false)}, sharp},
		{"with none looking, all count", []*viewer{looking(sharp, false), looking(auto, false)}, auto},
	} {
		tab := &tab{viewers: map[*viewer]struct{}{}}
		for _, v := range c.viewers {
			tab.viewers[v] = struct{}{}
		}
		if got := tab.qualityLocked(); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestBrowserQualityPlans(t *testing.T) {
	retina := browser.Viewport{Width: 1920, Height: 1080, Scale: 2}
	for _, c := range []struct {
		q    apppb.BrowserQuality
		step int
		want streamPlan
	}{
		{auto, 0, streamPlan{3840, 2160, 60, 6_000_000}},
		{auto, stepHalfRate, streamPlan{3840, 2160, 30, 3_000_000}},
		{auto, stepCSS, streamPlan{1920, 1080, 30, 2_073_600}},
		{saveData, 0, streamPlan{1920, 1080, 15, 1_000_000}},
		{sharp, 0, streamPlan{3840, 2160, 60, 12_000_000}},
	} {
		if got := plan(c.q, c.step, retina); got != c.want {
			t.Errorf("%v step %d: %+v, want %+v", c.q, c.step, got, c.want)
		}
	}
}

// Auto steps down to fewer frames, then CSS pixels, before it cuts bits,
// and comes back the other way; the fixed qualities only cut bits.
func TestBrowserQualityAutoStepsBeforeBlurring(t *testing.T) {
	retina := browser.Viewport{Width: 1920, Height: 1080, Scale: 2}
	p := plan(auto, 0, retina)
	st := &tabStream{quality: auto, bitrate: p.rate, target: p.rate, fps: p.fps}
	now := time.Now()
	later := func(d time.Duration) time.Time { now = now.Add(d); return now }
	if c := st.adapt(streamSignal{pressed: true}, retina, later(2*streamCut)); c.fps != 30 || st.bitrate != p.rate/2 {
		t.Fatalf("first step %+v at %d bits", c, st.bitrate)
	}
	if c := st.adapt(streamSignal{pressed: true}, retina, later(streamCut/2)); c != (streamChange{}) {
		t.Fatalf("stepped again within %v: %+v", streamCut, c)
	}
	if c := st.adapt(streamSignal{behind: true, pressed: true}, retina, later(2*streamCut)); !c.restream || st.step != stepCSS {
		t.Fatalf("second step %+v at %d", c, st.step)
	}
	// Started again at CSS pixels, as stream does.
	small := plan(auto, stepCSS, retina)
	st.bitrate, st.target, st.fps = small.rate, small.rate, small.fps
	if c := st.adapt(streamSignal{pressed: true}, retina, later(2*streamCut)); c != (streamChange{}) {
		t.Fatalf("a full queue alone cut bits: %+v", c)
	}
	if c := st.adapt(streamSignal{behind: true, pressed: true}, retina, later(2*streamCut)); c.rate != small.rate/2 {
		t.Fatalf("then bits %+v", c)
	}
	if c := st.adapt(streamSignal{}, retina, later(2*streamRaise)); c.rate != small.rate/2*5/4 {
		t.Fatalf("bits first back up %+v", c)
	}
	st.bitrate = st.target
	if c := st.adapt(streamSignal{}, retina, later(2*streamRaise)); !c.restream || st.step != stepHalfRate {
		t.Fatalf("then the size %+v at %d", c, st.step)
	}

	sharpPlan := plan(sharp, 0, retina)
	fixed := &tabStream{quality: sharp, bitrate: sharpPlan.rate, target: sharpPlan.rate, fps: 60}
	if c := fixed.adapt(streamSignal{behind: true, pressed: true}, retina, later(2*streamCut)); c.rate != sharpPlan.rate/2 || c.fps != 0 || c.restream {
		t.Fatalf("sharp behind %+v", c)
	}
}

func TestBrowserQualityCodecs(t *testing.T) {
	all := []string{browser.H264, browser.VP9, browser.AV1}
	if got := codecsFor(saveData, all); got[0] != browser.AV1 || len(got) != 3 {
		t.Fatalf("saving data: %v", got)
	}
	if got := codecsFor(auto, all); got[0] != browser.H264 {
		t.Fatalf("auto: %v", got)
	}
	// Without every viewer's AV1, saving data takes what they decode.
	if got := codecsFor(saveData, []string{browser.H264}); len(got) != 1 || got[0] != browser.H264 {
		t.Fatalf("saving data without AV1: %v", got)
	}
}

// An encoder slow at a screen's pixels has Auto go at CSS pixels at once,
// and back only after a hold that doubles each time.
func TestBrowserQualityAutoFollowsASlowEncoder(t *testing.T) {
	retina := browser.Viewport{Width: 1920, Height: 1080, Scale: 2}
	p := plan(auto, 0, retina)
	st := &tabStream{quality: auto, bitrate: p.rate, target: p.rate, fps: p.fps}
	now := time.Now()
	later := func(d time.Duration) time.Time { now = now.Add(d); return now }
	if c := st.adapt(streamSignal{slow: true}, retina, later(2*streamCut)); !c.restream || st.step != stepCSS || st.hold != streamRaise {
		t.Fatalf("slow encoder %+v at %d, hold %v", c, st.step, st.hold)
	}
	small := plan(auto, stepCSS, retina)
	st.bitrate, st.target = small.rate, small.rate
	if c := st.adapt(streamSignal{}, retina, later(streamRaise-time.Second)); c != (streamChange{}) {
		t.Fatalf("stepped back within its hold: %+v", c)
	}
	if c := st.adapt(streamSignal{}, retina, later(2*time.Second)); !c.restream || st.step != stepHalfRate {
		t.Fatalf("after its hold %+v at %d", c, st.step)
	}
	if c := st.adapt(streamSignal{slow: true}, retina, later(2*streamCut)); !c.restream || st.hold != 2*streamRaise {
		t.Fatalf("slow again %+v, hold %v", c, st.hold)
	}
	st.bitrate, st.target = small.rate, small.rate
	if c := st.adapt(streamSignal{}, retina, later(streamRaise+time.Second)); c != (streamChange{}) {
		t.Fatalf("stepped back within its doubled hold: %+v", c)
	}
	// Sharp, Save data and a screen of CSS pixels do not step for it.
	for _, other := range []*tabStream{{quality: sharp}, {quality: saveData}} {
		if c := other.adapt(streamSignal{slow: true}, retina, later(2*streamCut)); c != (streamChange{}) {
			t.Fatalf("%v stepped for a slow encoder: %+v", other.quality, c)
		}
	}
	flat := &tabStream{quality: auto}
	if c := flat.adapt(streamSignal{slow: true}, browser.Viewport{Width: 1920, Height: 1080, Scale: 1}, later(2*streamCut)); c != (streamChange{}) {
		t.Fatalf("stepped at CSS pixels for a slow encoder: %+v", c)
	}
}
