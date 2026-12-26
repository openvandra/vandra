package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestReplaySkipsAnsweredDialogs(t *testing.T) {
	started, answered := sentBefore([]byte("{\"type\":\"prompt\",\"id\":\"v3\"}\n{\"type\":\"extension_ui_response\",\"id\":\"answered\",\"cancelled\":true}\n"))
	if !started || !answered["answered"] || answered["pending"] {
		t.Fatalf("started %v, answered %v", started, answered)
	}
	out := &recorder{answer: allow}
	tr := &turn{out: out, answered: answered}
	tr.handle(context.Background(), record{Type: "extension_ui_request", raw: []byte(`{"id":"answered","method":"select","options":["yes"]}`)})
	tr.asks.Wait()
	if len(out.asked) != 0 {
		t.Fatalf("asked again: %v", out.asked)
	}
	started, _ = sentBefore([]byte("{\"type\":\"get_state\"}\n"))
	if started {
		t.Fatal("setup was taken for a turn")
	}
}

type replyBuffer struct{ bytes.Buffer }

func (*replyBuffer) Close() error { return nil }

func TestReplayAsksPendingDialogAndDetachesWithoutAnswer(t *testing.T) {
	input := &replyBuffer{}
	out := &recorder{}
	tr := &turn{out: out, p: &process{stdin: input}}
	raw := []byte(`{"id":"pending","method":"confirm"}`)
	tr.handle(context.Background(), record{Type: "extension_ui_request", raw: raw})
	tr.asks.Wait()
	var response struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(bytes.TrimSpace(input.Bytes()), &response) != nil || response.ID != "pending" || len(out.asked) != 1 {
		t.Fatalf("asked %v, reply %s", out.asked, input.String())
	}
	input.Reset()
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(app.ErrDetached)
	tr.answer(ctx, uiRequest{ID: "detached", Method: "confirm"})
	if input.Len() != 0 {
		t.Fatalf("answered on detach: %s", input.String())
	}
}
