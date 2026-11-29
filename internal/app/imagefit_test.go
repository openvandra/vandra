package app

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"testing"
)

func picturePNG(t testing.TB, w, h int, alpha uint8) []byte {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	// Noise, as a screenshot's detail, compresses little.
	r := uint32(1)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r = r*1664525 + 1013904223
			m.SetNRGBA(x, y, color.NRGBA{uint8(r >> 24), uint8(r >> 16), uint8(r >> 8), alpha})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A picture shown small is sent as a smaller copy, at most as large as
// asked, of its shape and kind; what it cannot shrink goes as it is.
func TestImageFitSendsASmallerCopy(t *testing.T) {
	f := newImageFit()
	ctx := context.Background()
	big := picturePNG(t, 1600, 1000, 255)
	out := f.fit(ctx, "image/x", big, 300)
	c, kind, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil || kind != "jpeg" || c.Width != 512 || c.Height != 320 || len(out) >= len(big) {
		t.Fatalf("an opaque picture: %s %dx%d, %d bytes of %d (%v)", kind, c.Width, c.Height, len(out), len(big), err)
	}
	if again := f.fit(ctx, "image/x", big, 400); !bytes.Equal(again, out) {
		t.Fatal("the copy was not kept for a side that rounds the same")
	}
	clear := picturePNG(t, 1600, 1000, 128)
	if _, kind, _ := image.DecodeConfig(bytes.NewReader(f.fit(ctx, "image/y", clear, 256))); kind != "png" {
		t.Fatalf("a see-through picture became a %s", kind)
	}
	small := picturePNG(t, 200, 100, 255)
	if out := f.fit(ctx, "image/z", small, 256); !bytes.Equal(out, small) {
		t.Fatal("a picture already that small was changed")
	}
	var anim bytes.Buffer
	frame := image.NewPaletted(image.Rect(0, 0, 1000, 1000), color.Palette{color.Black, color.White})
	if err := gif.EncodeAll(&anim, &gif.GIF{Image: []*image.Paletted{frame, frame}, Delay: []int{1, 1}}); err != nil {
		t.Fatal(err)
	}
	if out := f.fit(ctx, "image/a", anim.Bytes(), 128); !bytes.Equal(out, anim.Bytes()) {
		t.Fatal("an animation was changed")
	}
	if out := f.fit(ctx, "image/b", []byte("not a picture"), 128); string(out) != "not a picture" {
		t.Fatal("bytes that are no picture were changed")
	}
}

// The copies kept stay within their bound.
func TestImageFitKeepsWithinItsBound(t *testing.T) {
	f := newImageFit()
	for i := range 40 {
		f.keep(fitKey{side: i}, make([]byte, 1<<20))
	}
	if f.bytes > fitKept || len(f.byKey) != fitKept>>20 || f.order.Len() != len(f.byKey) {
		t.Fatalf("kept %d bytes in %d copies", f.bytes, len(f.byKey))
	}
}

func BenchmarkImageFitScreenshot(b *testing.B) {
	data := picturePNG(b, 2940, 1912, 255)
	b.ResetTimer()
	for range b.N {
		f := newImageFit()
		f.fit(context.Background(), "image/x", data, 640)
	}
}
