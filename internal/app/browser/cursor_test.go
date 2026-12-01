package browser

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestCursorChangesWithoutMoving(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	seen := make(chan Seen, 32)
	p, err := b.NewPage(ctx, `data:text/html,<body style="margin:0;height:100vh;cursor:grab">`, nil, func(s Seen) {
		select {
		case seen <- s:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	p.Settle(ctx, time.Second)
	wait := func(kind, value string) {
		t.Helper()
		for {
			select {
			case s := <-seen:
				if s.Kind == kind && s.Cursor == value {
					return
				}
			case <-ctx.Done():
				t.Fatalf("no %s %q", kind, value)
			}
		}
	}
	if err := p.Mouse(ctx, Mouse{Type: "mouseMoved", X: 300, Y: 100}); err != nil {
		t.Fatal(err)
	}
	wait("cursor", "grab")
	if err := p.Evaluate(ctx, `document.body.style.cursor="wait"`, nil); err != nil {
		t.Fatal(err)
	}
	wait("cursor", "wait")
	const custom = `url("data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jvH0AAAAASUVORK5CYII=") 0 0, pointer`
	raw, _ := json.Marshal(custom)
	if err := p.Evaluate(ctx, "document.body.style.cursor="+string(raw), nil); err != nil {
		t.Fatal(err)
	}
	wait("cursor", custom)
	if err := p.Evaluate(ctx, `document.body.style.cursor='url("http://127.0.0.1:1/cursor.png"), crosshair'`, nil); err != nil {
		t.Fatal(err)
	}
	wait("cursor", "crosshair")
}
