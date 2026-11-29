// Command fake-asr is a speech engine for end-to-end tests: it speaks the
// streaming protocol of hark's "ws" engine and makes out any take as the
// same words.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"net/http"

	"github.com/coder/websocket"
)

const words = "words from the fake engine"

func main() {
	listen := flag.String("listen", ":9001", "address to listen on")
	flag.Parse()
	log.Fatal(http.ListenAndServe(*listen, http.HandlerFunc(serve)))
}

func serve(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	ctx := r.Context()
	audio := 0
	for {
		kind, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		if kind == websocket.MessageBinary {
			if audio == 0 {
				send(ctx, c, map[string]any{"type": "result", "segments": []map[string]any{{"text": words}}})
			}
			audio += len(b)
			continue
		}
		var m struct{ Type string }
		if json.Unmarshal(b, &m) != nil || m.Type != "finish" {
			continue
		}
		if audio == 0 {
			send(ctx, c, map[string]any{"type": "error", "message": "no audio"})
			return
		}
		send(ctx, c, map[string]any{"type": "result", "segments": []map[string]any{{"text": words, "final": true}}})
		send(ctx, c, map[string]any{"type": "done"})
		log.Printf("made out a take of %d bytes", audio)
		return
	}
}

func send(ctx context.Context, c *websocket.Conn, m map[string]any) {
	b, _ := json.Marshal(m)
	_ = c.Write(ctx, websocket.MessageText, b)
}
