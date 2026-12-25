package fakeagent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// ShotPrefix starts a prompt that makes the agent take pretend screenshots
// before it replies: "shot" takes one, "shot 3" three, and "shot big" one
// of noise too large to be shown unasked.
const ShotPrefix = "shot"

// maxShots bounds the screenshots of one prompt.
const maxShots = 8

// shots returns how many screenshots prompt asks for; -1 is one big one.
func shots(prompt string) (int, bool) {
	rest, ok := strings.CutPrefix(prompt, ShotPrefix)
	if !ok {
		return 0, false
	}
	rest = strings.TrimSpace(rest)
	switch rest {
	case "":
		return 1, true
	case "big":
		return -1, true
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 1 {
		return 0, false
	}
	return min(n, maxShots), true
}

// shoot pretends to take n screenshots, each a picture of its own size and
// colour.
func (a Agent) shoot(ctx context.Context, enc *json.Encoder, n int, out app.Output) error {
	call := line{ID: newID(), Role: "tool", Text: "screenshot", CallID: newID()}
	if err := out.Live(app.Live{Item: item(call)}); err != nil {
		return err
	}
	if err := enc.Encode(call); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(10 * a.Delay):
	}
	if n < 0 {
		result := line{ID: newID(), Role: "result", Text: "a big screenshot", CallID: call.CallID, Images: [][]byte{noise(1600, 1200)}}
		if err := out.Live(app.Live{Item: item(result)}); err != nil {
			return err
		}
		return enc.Encode(result)
	}
	result := line{ID: newID(), Role: "result", Text: strconv.Itoa(n) + " screenshot(s)", CallID: call.CallID}
	for i := range n {
		b, err := picture(640+80*i, 400+40*i, i)
		if err != nil {
			return err
		}
		result.Images = append(result.Images, b)
	}
	if err := out.Live(app.Live{Item: item(result)}); err != nil {
		return err
	}
	return enc.Encode(result)
}

// picture draws a w by h PNG: a diagonal gradient, its hue set by i.
func picture(w, h, i int) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			t := uint8(255 * (x + y) / (w + h))
			c := [3]uint8{t, 255 - t, 128}
			img.Set(x, y, color.RGBA{c[i%3], c[(i+1)%3], c[(i+2)%3], 255})
		}
	}
	var b bytes.Buffer
	err := png.Encode(&b, img)
	return b.Bytes(), err
}

// noise draws a w by h PNG of random pixels, which does not compress.
func noise(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	_, _ = rand.Read(img.Pix)
	var b bytes.Buffer
	_ = (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&b, img)
	return b.Bytes()
}
