package agentplugin

import (
	"encoding/json"
	"testing"
)

// A frame sized exactly never grows while built, so the one buffer write
// clears is the only one that held a serve's seal key.
func TestEncodeSizesFrameExactly(t *testing.T) {
	id := int64(-42)
	for _, m := range []*message{
		{ID: &id, Method: "serve", Params: json.RawMessage(`{"turn":{"sealKey":"c3ludGhldGlj"}}`)},
		{ID: &id, Result: json.RawMessage(`{}`)},
		{ID: &id, Error: &wireError{Code: 1, Message: "synthetic"}},
		{Method: "cancel"},
	} {
		b, err := m.encode()
		if err != nil {
			t.Fatal(err)
		}
		if cap(b) != len(b) || !json.Valid(b) {
			t.Fatalf("frame %q: len %d cap %d", b, len(b), cap(b))
		}
	}
}
