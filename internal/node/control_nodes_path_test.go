package node

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
)

func TestNodeOwnerPathJSON(t *testing.T) {
	for _, path := range []keywire.Path{
		{},
		{Kind: "direct", RTT: 300 * time.Microsecond},
		{Kind: "relayed", Via: "wss://relay.example.com/", RTT: 48*time.Millisecond + time.Microsecond},
		{Kind: "forwarded", Via: "01020304", RTT: 12 * time.Millisecond},
	} {
		row := nodeOwner(keywire.Owner{Name: "Target"}, path)
		b, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if got["path"] != path.Kind || got["via"] != path.Via || got["rtt_ms"] != float64((path.RTT+time.Millisecond-1).Milliseconds()) {
			t.Fatalf("path JSON = %s", b)
		}
	}
}
