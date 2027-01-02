package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"time"
)

// ackTimeout bounds acknowledging a frame, which lets the browser send
// the next.
const ackTimeout = 5 * time.Second

// Frame is a picture of the page's viewport.
type Frame struct {
	// JPEG is the picture.
	JPEG []byte
	// Width and Height are the viewport's, in CSS pixels.
	Width, Height float64
	// ScrollX and ScrollY are the page's scroll offset, in CSS pixels.
	ScrollX, ScrollY float64
}

// DefaultViewport is the size a page is laid out at until a viewer sets
// its own.
var DefaultViewport = Viewport{Width: screenWidth * 2 / 3, Height: screenHeight * 2 / 3, Scale: 1}

// Viewport is the size pages are laid out at.
type Viewport struct {
	Width, Height int
	// Scale is the device's pixels per CSS pixel.
	Scale  float64
	Mobile bool
}

// SetViewport lays the page out at v, on a screen that fits it. The
// window stays as large as the screen, as a maximized one is: one
// resized while a page is shown changes what its frames show.
func (p *Page) SetViewport(ctx context.Context, v Viewport) error {
	return p.Call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width": v.Width, "height": v.Height, "deviceScaleFactor": v.Scale, "mobile": v.Mobile,
		"screenWidth": max(screenWidth, v.Width), "screenHeight": max(screenHeight, v.Height),
	}, nil)
}

// Watch passes the page's frames to frame, which must not block, until
// Unwatch; the browser sends the next once one is taken. quality is the
// JPEG's, 0 to 100.
func (p *Page) Watch(ctx context.Context, quality int, frame func(Frame)) error {
	p.mu.Lock()
	p.frame = frame
	p.mu.Unlock()
	// Bounded in pixels, so a frame stays well within a channel message.
	return p.Call(ctx, "Page.startScreencast", map[string]any{"format": "jpeg", "quality": quality, "maxWidth": 3840, "maxHeight": 2400}, nil)
}

// Unwatch stops the frames.
func (p *Page) Unwatch(ctx context.Context) error {
	p.mu.Lock()
	p.frame = nil
	p.mu.Unlock()
	return p.Call(ctx, "Page.stopScreencast", nil, nil)
}

// handle takes the page's own events and passes the others on.
func (p *Page) handle(e Event) {
	switch e.Method {
	case "Target.detachedFromTarget":
		p.end()
		return
	case "Input.dragIntercepted":
		p.dragged(e)
		return
	}
	if e.Method != "Page.screencastFrame" {
		if p.events != nil {
			p.events(e)
		}
		return
	}
	var f struct {
		Data      string `json:"data"`
		SessionID int    `json:"sessionId"`
		Metadata  struct {
			DeviceWidth  float64 `json:"deviceWidth"`
			DeviceHeight float64 `json:"deviceHeight"`
			ScrollX      float64 `json:"scrollOffsetX"`
			ScrollY      float64 `json:"scrollOffsetY"`
		} `json:"metadata"`
	}
	if json.Unmarshal(e.Params, &f) != nil {
		return
	}
	// Acknowledged off the reading goroutine, which the reply must reach.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ackTimeout)
		defer cancel()
		_ = p.Call(ctx, "Page.screencastFrameAck", map[string]any{"sessionId": f.SessionID}, nil)
	}()
	p.mu.Lock()
	frame := p.frame
	p.mu.Unlock()
	data, err := base64.StdEncoding.DecodeString(f.Data)
	if frame == nil || err != nil {
		return
	}
	frame(Frame{JPEG: data, Width: f.Metadata.DeviceWidth, Height: f.Metadata.DeviceHeight, ScrollX: f.Metadata.ScrollX, ScrollY: f.Metadata.ScrollY})
}

// Snapshot takes a picture of the viewport now, for a page that has not
// changed since frames were asked for and so sends none.
func (p *Page) Snapshot(ctx context.Context, quality int) (Frame, error) {
	var shot struct {
		Data string `json:"data"`
	}
	// Capture before reading layout metrics: SetViewport applies to the
	// renderer asynchronously, while captureScreenshot synchronizes the
	// compositor frame first.
	if err := p.Call(ctx, "Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": quality}, &shot); err != nil {
		return Frame{}, err
	}
	var m struct {
		Viewport struct {
			Width  float64 `json:"clientWidth"`
			Height float64 `json:"clientHeight"`
			X      float64 `json:"pageX"`
			Y      float64 `json:"pageY"`
		} `json:"cssVisualViewport"`
	}
	if err := p.Call(ctx, "Page.getLayoutMetrics", nil, &m); err != nil {
		return Frame{}, err
	}
	data, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		return Frame{}, err
	}
	return Frame{JPEG: data, Width: m.Viewport.Width, Height: m.Viewport.Height, ScrollX: m.Viewport.X, ScrollY: m.Viewport.Y}, nil
}
