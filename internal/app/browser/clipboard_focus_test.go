package browser

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestPasteDropsWhenInitialFocusDocumentChanged(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	replies := make(chan []byte, 1)
	defer close(replies)
	inserted := false
	conn := newConn(func() ([]byte, error) {
		data, ok := <-replies
		if !ok {
			return nil, ErrClosed
		}
		return data, nil
	}, func(_ context.Context, data []byte) error {
		var request message
		if err := json.Unmarshal(data, &request); err != nil {
			return err
		}
		reply := message{ID: request.ID, Result: json.RawMessage(`{}`)}
		switch request.Method {
		case "Page.createIsolatedWorld":
			reply.Error = &Error{Code: -32000, Message: "document changed"}
		case "Runtime.releaseObjectGroup":
		case "Input.insertText":
			inserted = true
		default:
			t.Errorf("uncertain frame focus exposed text through %s", request.Method)
		}
		encoded, _ := json.Marshal(reply)
		replies <- encoded
		return nil
	}, nil)
	p := &Page{b: &Browser{c: conn}, session: "page", frameID: "main", life: ctx}
	if err := p.Paste(ctx, Clip{Text: "synthetic private text"}); err != nil {
		t.Fatal(err)
	}
	if inserted {
		t.Fatal("changed initial focus received native insertion")
	}
}
