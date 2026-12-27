package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/coder/websocket"
)

func voiceServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		conn.SetReadLimit(16 * 1024)
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		_, start, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var message struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(start, &message) != nil || message.Type != "start" {
			return
		}
		send := func(value any) error {
			data, err := json.Marshal(value)
			if err != nil {
				return err
			}
			return conn.Write(ctx, websocket.MessageText, data)
		}
		total := 0
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if kind == websocket.MessageBinary {
				if len(data)%2 != 0 || total+len(data) > 32000 {
					return
				}
				total += len(data)
				if send(map[string]any{"type": "result", "segments": []any{map[string]any{"text": "Synthetic dictated"}}}) != nil {
					return
				}
				continue
			}
			if json.Unmarshal(data, &message) != nil || message.Type != "finish" || total == 0 {
				return
			}
			if send(map[string]any{"type": "result", "segments": []any{map[string]any{"text": "Synthetic dictated words", "final": true, "audio_range": map[string]any{"start_sample": 0, "end_sample": total / 2}}}}) != nil {
				return
			}
			_ = send(map[string]any{"type": "done"})
			return
		}
	}))
}
