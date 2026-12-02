package app

import (
	"slices"

	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// A page's one stream goes at the most frugal picture its viewers ask for:
// it cannot be both, and a viewer saving data, or on a slow link, is held
// to what it asked; one asking for more sees less than it might instead.
// Viewers looking at the page count; those that are not count only when
// none is.
const (
	auto     = apppb.BrowserQuality_BROWSER_QUALITY_AUTO
	saveData = apppb.BrowserQuality_BROWSER_QUALITY_SAVE_DATA
	sharp    = apppb.BrowserQuality_BROWSER_QUALITY_SHARP
)

// frugality orders qualities, the most frugal first.
func frugality(q apppb.BrowserQuality) int {
	switch q {
	case saveData:
		return 0
	case sharp:
		return 2
	}
	return 1
}

// qualityLocked is the picture the page's stream goes at.
func (t *tab) qualityLocked() apppb.BrowserQuality {
	pick := func(viewing bool) (apppb.BrowserQuality, bool) {
		q, found := sharp, false
		for v := range t.viewers {
			if !v.video || (viewing && !v.isViewing()) {
				continue
			}
			if !found || frugality(v.quality) < frugality(q) {
				q, found = v.quality, true
			}
		}
		return q, found
	}
	q, ok := pick(true)
	if !ok {
		q, ok = pick(false)
	}
	if !ok || q == apppb.BrowserQuality_BROWSER_QUALITY_UNSPECIFIED {
		return auto
	}
	return q
}

// streamPlan is what a stream goes at: width by height device pixels,
// frames and bits a second.
type streamPlan struct {
	width, height, fps, rate int
}

// Auto, falling behind, steps down: to 30 frames a second, then, on a
// screen of more pixels than CSS ones, to CSS pixels; only then are its
// bits cut. A smaller picture keeps text sharp where fewer bits blur it.
const (
	stepHalfRate = 1
	stepCSS      = 2
)

// steps is how far Auto steps down at vp.
func steps(vp browser.Viewport) int {
	if vp.Scale > 1 {
		return stepCSS
	}
	return stepHalfRate
}

// plan is how a stream of quality q, stepped down step times, goes at vp.
func plan(q apppb.BrowserQuality, step int, vp browser.Viewport) streamPlan {
	scale, fps := vp.Scale, 60
	switch {
	case q == saveData:
		scale, fps = min(scale, 1), 15
	case q == auto && step >= stepCSS:
		scale, fps = min(scale, 1), 30
	case q == auto && step >= stepHalfRate:
		fps = 30
	}
	w, h := int(float64(vp.Width)*scale), int(float64(vp.Height)*scale)
	var rate int
	switch q {
	case saveData:
		rate = min(max(w*h/2, streamFloor), 1_000_000)
	case sharp:
		rate = min(max(w*h*4, 2_000_000), 12_000_000)
	default:
		// Fewer frames with as many bits would spend them on each: the
		// bits go down with the frames, as falling behind asks.
		rate = streamRate(w, h) * fps / 60
	}
	return streamPlan{width: w, height: h, fps: fps, rate: rate}
}

// codecsFor are codecs ordered for quality q. Saving data, AV1 goes first
// where every viewer decodes it: it took about half the bits for text and
// kept its frames where H.264 dropped them, for more of the Node's
// processor, as the browser encodes it in software. Otherwise H.264,
// which the machine encodes, stays first and AV1 last.
func codecsFor(q apppb.BrowserQuality, codecs []string) []string {
	if q != saveData || !slices.Contains(codecs, browser.AV1) {
		return codecs
	}
	return append([]string{browser.AV1}, slices.DeleteFunc(slices.Clone(codecs), func(c string) bool { return c == browser.AV1 })...)
}
