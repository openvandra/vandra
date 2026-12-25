package node

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
)

func TestNodeOwnerPathJSON(t *testing.T) {
	for _, tc := range []struct {
		path keywire.Path
		via  string
	}{
		{},
		{keywire.Path{Kind: "direct", RTT: 300 * time.Microsecond}, ""},
		{keywire.Path{Kind: "relayed", Via: "wss://user@relay.example.test:443/private?secret=value", RTT: 48*time.Millisecond + time.Microsecond}, "relay.example.test:443"},
		{keywire.Path{Kind: "relayed", Via: "wss://bad%host/private"}, ""},
		{keywire.Path{Kind: "forwarded", Via: "01020304", RTT: 12 * time.Millisecond}, "abcdef123456"},
		{keywire.Path{Kind: "forwarded", Via: "unknown"}, ""},
	} {
		path := tc.path
		row := nodeOwner(keywire.Owner{Name: "Target"}, path, map[string]string{"01020304": "abcdef123456"})
		b, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if got["path"] != path.Kind || got["via"] != tc.via || got["rtt_ms"] != float64((path.RTT+time.Millisecond-1).Milliseconds()) {
			t.Fatalf("path JSON = %s", b)
		}
	}
}
