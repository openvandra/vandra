package app

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"image"
	"image/jpeg"
	"image/png"
	"sync"

	"golang.org/x/image/draw"
)

const (
	// fitSides are the sides copies are made at: one asked for is rounded
	// up to the next, so that the copies kept serve many asks.
	minFitSide, maxFitSide = 128, 2048
	// maxFitPixels bounds the pictures copies are made of; larger ones are
	// sent as they are.
	maxFitPixels = 50 << 20
	// fitKept bounds the bytes of the copies kept.
	fitKept = 32 << 20
	// fitting bounds the copies made at once.
	fitting = 2
)

// imageFit makes smaller copies of pictures for clients that show them
// small, keeping the latest made.
type imageFit struct {
	slots chan struct{}

	mu    sync.Mutex
	order *list.List // of *fitCopy, latest first
	byKey map[fitKey]*list.Element
	bytes int
}

type fitKey struct {
	sum  [sha256.Size]byte
	side int
}

type fitCopy struct {
	key  fitKey
	data []byte
}

func newImageFit() *imageFit {
	return &imageFit{slots: make(chan struct{}, fitting), order: list.New(), byKey: map[fitKey]*list.Element{}}
}

// fit returns a copy of data no wider nor taller than side, or data where
// it is already as small, is no picture it can draw (an animation, say),
// or the copy would be no smaller.
func (f *imageFit) fit(ctx context.Context, _ string, data []byte, side int) []byte {
	side = fitSide(side)
	c, kind, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || kind != "png" && kind != "jpeg" || max(c.Width, c.Height) <= side || c.Width*c.Height > maxFitPixels {
		return data
	}
	key := fitKey{sha256.Sum256(data), side}
	if out, ok := f.kept(key); ok {
		return out
	}
	select {
	case f.slots <- struct{}{}:
		defer func() { <-f.slots }()
	case <-ctx.Done():
		return data
	}
	out := shrink(data, side)
	if len(out) == 0 || len(out) >= len(data) {
		return data
	}
	f.keep(key, out)
	return out
}

// fitSide rounds side up to the next side copies are made at.
func fitSide(side int) int {
	s := minFitSide
	for s < side && s < maxFitSide {
		s *= 2
	}
	return s
}

// shrink draws the picture in data no wider nor taller than side, as a
// JPEG where it is opaque and a PNG otherwise; nil if it cannot.
func shrink(data []byte, side int) []byte {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w >= h {
		w, h = side, max(1, h*side/w)
	} else {
		w, h = max(1, w*side/h), side
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	var out bytes.Buffer
	if dst.Opaque() {
		err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85})
	} else {
		err = png.Encode(&out, dst)
	}
	if err != nil {
		return nil
	}
	return out.Bytes()
}

func (f *imageFit) kept(key fitKey) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.byKey[key]
	if !ok {
		return nil, false
	}
	f.order.MoveToFront(e)
	return e.Value.(*fitCopy).data, true
}

func (f *imageFit) keep(key fitKey, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.byKey[key]; ok || len(data) > fitKept {
		return
	}
	f.byKey[key] = f.order.PushFront(&fitCopy{key, data})
	f.bytes += len(data)
	for f.bytes > fitKept {
		last := f.order.Back()
		c := f.order.Remove(last).(*fitCopy)
		delete(f.byKey, c.key)
		f.bytes -= len(c.data)
	}
}
