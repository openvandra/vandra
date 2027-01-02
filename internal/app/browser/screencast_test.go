package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

// Snapshot must capture before reading layout metrics so a resize whose
// visual properties synchronize on capture does not return the old size.
func TestSnapshotReadsLayoutMetricsAfterCapture(t *testing.T) {
	replies := make(chan []byte, 4)
	t.Cleanup(func() { close(replies) })
	var methods []string
	captured := false
	jpegBytes := []byte("synthetic-320x240-jpeg")
	c := newConn(
		func() ([]byte, error) {
			data, ok := <-replies
			if !ok {
				return nil, ErrClosed
			}
			return data, nil
		},
		func(_ context.Context, data []byte) error {
			var req message
			if err := json.Unmarshal(data, &req); err != nil {
				return err
			}
			methods = append(methods, req.Method)
			var result any
			switch req.Method {
			case "Page.captureScreenshot":
				captured = true
				result = map[string]string{"data": base64.StdEncoding.EncodeToString(jpegBytes)}
			case "Page.getLayoutMetrics":
				w, h := 1280.0, 720.0
				if captured {
					w, h = 320.0, 240.0
				}
				result = map[string]any{
					"cssVisualViewport": map[string]float64{
						"clientWidth":  w,
						"clientHeight": h,
						"pageX":        4,
						"pageY":        8,
					},
				}
			default:
				return errors.New("unexpected method: " + req.Method)
			}
			raw, err := json.Marshal(result)
			if err != nil {
				return err
			}
			msg, err := json.Marshal(message{ID: req.ID, Result: raw})
			if err != nil {
				return err
			}
			replies <- msg
			return nil
		},
		nil,
	)
	p := &Page{b: &Browser{c: c}, session: "s1"}
	f, err := p.Snapshot(context.Background(), 70)
	if err != nil {
		t.Fatal(err)
	}
	wantMethods := []string{"Page.captureScreenshot", "Page.getLayoutMetrics"}
	if !slices.Equal(methods, wantMethods) {
		t.Fatalf("CDP calls %v, want %v", methods, wantMethods)
	}
	if f.Width != 320 || f.Height != 240 || f.ScrollX != 4 || f.ScrollY != 8 || !bytes.Equal(f.JPEG, jpegBytes) {
		t.Fatalf("got frame %dx%d scroll (%g,%g) %q", int(f.Width), int(f.Height), f.ScrollX, f.ScrollY, f.JPEG)
	}
}

func TestSnapshotStopsWhenCaptureFails(t *testing.T) {
	replies := make(chan []byte, 4)
	t.Cleanup(func() { close(replies) })
	var methods []string
	c := newConn(
		func() ([]byte, error) {
			data, ok := <-replies
			if !ok {
				return nil, ErrClosed
			}
			return data, nil
		},
		func(_ context.Context, data []byte) error {
			var req message
			if err := json.Unmarshal(data, &req); err != nil {
				return err
			}
			methods = append(methods, req.Method)
			msg, err := json.Marshal(message{ID: req.ID, Error: &Error{Code: -32000, Message: "capture failed"}})
			if err != nil {
				return err
			}
			replies <- msg
			return nil
		},
		nil,
	)
	p := &Page{b: &Browser{c: c}, session: "s1"}
	_, err := p.Snapshot(context.Background(), 70)
	var refused *Error
	if !errors.As(err, &refused) || refused.Message != "capture failed" {
		t.Fatalf("got error %v", err)
	}
	if !slices.Equal(methods, []string{"Page.captureScreenshot"}) {
		t.Fatalf("CDP calls %v, want only Page.captureScreenshot", methods)
	}
}
