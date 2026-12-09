package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func syntheticRetry(anchor string) retryPoint {
	sum := sha256.Sum256([]byte("discarded"))
	key := sha256.Sum256([]byte(anchor))
	return retryPoint{Anchor: hex.EncodeToString(key[:]), Bytes: len("discarded"), Thinking: hex.EncodeToString(sum[:]), Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"text","text":"synthetic retry"}]}`)}}
}

func TestRetryReplayBoundsSurviveRestart(t *testing.T) {
	a := &Agent{Engine: t.TempDir()}
	key := derived("retry store test")
	for i := 0; i < maxRetryPoints+1; i++ {
		if err := a.saveRetryPoint(key, syntheticRetry(fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	fresh := &Agent{Engine: a.Engine}
	points := fresh.retryPoints(key)
	if len(points) != maxRetryPoints || points[0].Anchor != syntheticRetry("1").Anchor {
		t.Fatal("retry points are not bounded across restart")
	}
	// Updating one point replaces it, rather than accumulating another entry.
	if err := fresh.saveRetryPoint(key, points[0]); err != nil {
		t.Fatal(err)
	}
	if len(fresh.retryPoints(key)) != maxRetryPoints {
		t.Fatal("duplicate retry point")
	}
	if err := fresh.saveRetryPoint(key, retryPoint{Anchor: points[0].Anchor}); err != nil {
		t.Fatal(err)
	}
	if len(fresh.retryPoints(key)) != maxRetryPoints-1 {
		t.Fatal("a replaced answer retained its earlier retry")
	}
	for i := 0; i < maxRetryFiles; i++ {
		if err := a.saveRetryPoint(derived("conversation", fmt.Sprint(i)), syntheticRetry("point")); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(a.Engine, "retry-replay"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != maxRetryFiles {
		t.Fatalf("%d retry files", len(entries))
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 || info.Size() > maxRetryFile {
			t.Fatalf("retry file permissions or size: %s", entry.Name())
		}
	}
}

func TestRetryReplayRejectsInvalidRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "retry.json")
	point := syntheticRetry("point")
	for _, contents := range []string{
		"{incomplete",
		strings.Repeat(" ", maxRetryFile+1),
	} {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		if len(readRetryPoints(path)) != 0 {
			t.Fatal("invalid replay accepted")
		}
	}
	for _, message := range []json.RawMessage{
		json.RawMessage(`{"role":"assistant","content":"synthetic retry"}`),
		json.RawMessage(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"synthetic"}]}`),
		json.RawMessage(`{"role":"user","content":"` + strings.Repeat("x", maxRetryMessage) + `"}`),
	} {
		point.Messages = []json.RawMessage{message}
		b, _ := json.Marshal([]retryPoint{point})
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if len(readRetryPoints(path)) != 0 {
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
