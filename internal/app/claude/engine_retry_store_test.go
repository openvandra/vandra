package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func syntheticRetry(anchor string) retryPoint {
	sum := sha256.Sum256([]byte("discarded"))
	key := sha256.Sum256([]byte(anchor))
	return retryPoint{Anchor: hex.EncodeToString(key[:]), Bytes: len("discarded"), Thinking: hex.EncodeToString(sum[:]), Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"text","text":"synthetic retry"}]}`)}}
}

func TestRetryReplayBounds(t *testing.T) {
	a := &Agent{Engine: t.TempDir()}
	key := derived("retry store test")
	for i := 0; i < maxRetryPoints+1; i++ {
		if err := a.saveRetryPoint(key, syntheticRetry(fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	fresh := &Agent{Engine: a.Engine}
	if len(fresh.retryPoints(key)) != 0 {
		t.Fatal("survived restart")
	}
	points := a.retryPoints(key)
	if len(points) != maxRetryPoints || points[0].Anchor != syntheticRetry("1").Anchor {
		t.Fatal("retry points are not bounded across restart")
	}
	// Updating one point replaces it, rather than accumulating another entry.
	if err := a.saveRetryPoint(key, points[0]); err != nil {
		t.Fatal(err)
	}
	if len(a.retryPoints(key)) != maxRetryPoints {
		t.Fatal("duplicate retry point")
	}
	if err := a.saveRetryPoint(key, retryPoint{Anchor: points[0].Anchor}); err != nil {
		t.Fatal(err)
	}
	if len(a.retryPoints(key)) != maxRetryPoints-1 {
		t.Fatal("a replaced answer retained its earlier retry")
	}
	for i := 0; i < maxRetryEntries; i++ {
		if err := a.saveRetryPoint(derived("conversation", fmt.Sprint(i)), syntheticRetry("point")); err != nil {
			t.Fatal(err)
		}
	}
	if len(a.retries) != maxRetryEntries || a.retryPoints(key) != nil {
		t.Fatal("LRU bound")
	}
	if entries, err := os.ReadDir(a.Engine); err != nil || len(entries) != 0 {
		t.Fatal("disk replay")
	}
	a.trimRetries(time.Now().Add(keptTTL))
	if len(a.retries) != 0 {
		t.Fatal("expired replay")
	}
	a.retries[key] = &retryEntry{data: make([]byte, maxRetryBytes+1), used: time.Now()}
	a.trimRetries(time.Now())
	if len(a.retries) != 0 {
		t.Fatal("byte bound")
	}
}

func TestRetryReplayRejectsInvalidRecords(t *testing.T) {
	point := syntheticRetry("point")
	for _, message := range []json.RawMessage{
		json.RawMessage(`{"role":"assistant","content":"synthetic retry"}`),
		json.RawMessage(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"synthetic"}]}`),
		json.RawMessage(`{"role":"user","content":"` + strings.Repeat("x", maxRetryMessage) + `"}`),
	} {
		point.Messages = []json.RawMessage{message}
		b, _ := json.Marshal([]retryPoint{point})
		if len(decodeRetry(b)) != 0 {
			t.Fatal("invalid retry message accepted")
		}
	}
}

func TestRetryReplayKeepsEditedReasoning(t *testing.T) {
	point := syntheticRetry("point")
	sig := sha256.Sum256([]byte("sig"))
	point.SignatureBytes, point.Signature = 3, hex.EncodeToString(sig[:])
	said := []any{thinkingBlock{Type: "thinking", Thinking: "discardedkept", Signature: "sigsig"}, saidText{Type: "text", Text: "ok"}}
	kept, ok := retrySaid(said, point)
	if !ok || kept[0].(thinkingBlock).Thinking != "kept" || kept[0].(thinkingBlock).Signature != "sig" {
		t.Fatal("merged reasoning was not restored")
	}
	edited := []any{thinkingBlock{Type: "thinking", Thinking: "changedkept", Signature: "sig"}, saidText{Type: "text", Text: "ok"}}
	if _, ok := retrySaid(edited, point); ok || edited[0].(thinkingBlock).Thinking != "changedkept" {
		t.Fatal("edited reasoning was discarded")
	}
}
