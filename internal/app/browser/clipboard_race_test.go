package browser

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPasteDoesNotSurviveItsAuthorizedFocusOrDocument(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<body style="margin:0"><input id=i>`))
	}))
	defer other.Close()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<body style="margin:0"><input id=i><iframe style="position:absolute;left:0;top:80px;border:0" src="%s"></iframe>`, other.URL)
	}))
	defer site.Close()
	for _, navigation := range []bool{false, true} {
		t.Run(fmt.Sprint("navigation=", navigation), func(t *testing.T) {
			p, err := b.NewPage(ctx, site.URL, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = p.Close(ctx) }()
			p.Settle(ctx, time.Second)
			if err := p.Evaluate(ctx, `document.getElementById('i').focus();navigator.clipboard.writeText('parent baseline')`, nil); err != nil {
				t.Fatal(err)
			}
			const secret = "synthetic-authorized-paste"
			held := make(chan []byte, 1)
			b.c.wmu.Lock()
			send := b.c.send
			holding := true
			b.c.send = func(ctx context.Context, data []byte) error {
				if holding && bytes.Contains(data, []byte(secret)) {
					holding = false
					held <- bytes.Clone(data)
					return nil
				}
				return send(ctx, data)
			}
			b.c.wmu.Unlock()
			defer func() { b.c.wmu.Lock(); b.c.send = send; b.c.wmu.Unlock() }()
			done := make(chan error, 1)
			go func() { done <- p.Paste(ctx, Clip{Text: secret}) }()
			var delivery []byte
			select {
			case delivery = <-held:
			case <-ctx.Done():
				t.Fatal("paste did not reach delivery")
			}
			if navigation {
				if err := p.Navigate(ctx, other.URL); err != nil {
					t.Fatal(err)
				}
				p.Settle(ctx, time.Second)
			} else {
				for _, kind := range []string{"mousePressed", "mouseReleased"} {
					if err := p.Mouse(ctx, Mouse{Type: kind, X: 40, Y: 90, Button: "left", Clicks: 1}); err != nil {
						t.Fatal(err)
					}
				}
			}
			b.c.wmu.Lock()
			err = send(ctx, delivery)
			b.c.wmu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			var text string
			if err := p.Evaluate(ctx, `navigator.clipboard.readText()`, &text); err != nil {
				t.Fatal(err)
			}
			want := "parent baseline"
			if navigation {
				want = ""
			}
			var inserted string
			expression := `document.getElementById('i').value`
			if !navigation {
				target, cleanup := p.clipboardTarget(ctx, true)
				if target == nil {
					t.Fatal("missing focused frame")
				}
				var result struct {
					Result struct {
						Value string `json:"value"`
					} `json:"result"`
				}
				err := target.page.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": target.node, "functionDeclaration": "function(){return this.value}", "returnByValue": true}, &result)
				cleanup()
				if err != nil {
					t.Fatal(err)
				}
				inserted = result.Result.Value
			} else if err := p.Evaluate(ctx, expression, &inserted); err != nil {
				t.Fatal(err)
			}
			if inserted != "" {
				t.Fatalf("new focus received %q", inserted)
			}

			if text != want {
				t.Fatalf("unauthorized document read %q, want %q", text, want)
			}
		})
	}
}
