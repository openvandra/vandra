package claude

import (
	"encoding/json"
	"testing"
)

// A bridge's answer says how long its cache writes are kept where the
// model said, and leaves the split out where it did not add up.
func TestBridgeUsageKeepsTheCacheLifetimes(t *testing.T) {
	for _, tc := range []struct {
		name, usage string
		m5, h1      int64
		split       bool
	}{
		{"split", `{"input_tokens":1,"cache_creation_input_tokens":30,"cache_creation":{"ephemeral_5m_input_tokens":10,"ephemeral_1h_input_tokens":20}}`, 10, 20, true},
		{"no split", `{"input_tokens":1,"cache_creation_input_tokens":30}`, 0, 0, false},
		{"a split of zeros", `{"input_tokens":1,"cache_creation_input_tokens":30,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0}}`, 0, 0, false},
	} {
		var ev streamEvent
		if err := json.Unmarshal([]byte(`{"type":"message_start","message":{"usage":`+tc.usage+`}}`), &ev); err != nil {
			t.Fatal(err)
		}
		a := &answering{}
		a.addUsage(ev.Message.Usage)
		u := a.usage.bridgeUsage(0)
		if u.GetCacheWrite() != 30 || (u.CacheWrite_5M != nil) != tc.split || u.GetCacheWrite_5M() != tc.m5 || u.GetCacheWrite_1H() != tc.h1 {
			t.Errorf("%s: %v", tc.name, u)
		}
	}
}
