//go:build bridgereal || claudereal

package claude

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
)

// realEnv has a real Claude Code, run by a test, use home and config only,
// and a fake model at url with a synthetic key: never an account.
func realEnv(t *testing.T, home, config, url string) {
	for key, value := range map[string]string{
		"HOME": home, "CLAUDE_CONFIG_DIR": config,
		"ANTHROPIC_API_KEY": "synthetic-key", "ANTHROPIC_BASE_URL": url,
		"ANTHROPIC_MODEL": "claude-fake", "ANTHROPIC_SMALL_FAST_MODEL": "claude-fake",
		"DISABLE_AUTOUPDATER": "1", "DISABLE_TELEMETRY": "1", "DISABLE_ERROR_REPORTING": "1",
	} {
		t.Setenv(key, value)
	}
}

func newRealEngine(t *testing.T, url string) *Agent {
	home := t.TempDir()
	config := filepath.Join(home, ".claude")
	realEnv(t, home, config, url)
	a := &Agent{Command: "claude", Projects: filepath.Join(config, "projects"), Engine: filepath.Join(home, "engine")}
	t.Cleanup(a.Close)
	return a
}

// syntheticPNG is a one-pixel image.
var syntheticPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82")

// modelRead is what a request had the model read, but for where Claude
// Code marks the cache.
type modelRead struct {
	system, tools, thinking string
	model                   string
	messages                []string
}

func modelReads(t *testing.T, model *fakemodel.Anthropic, marker string) []modelRead {
	t.Helper()
	var reads []modelRead
	for _, req := range model.Requests() {
		if !bytes.Contains(req.Body, []byte(marker)) {
			continue
		}
		var r struct {
			System, Tools, Thinking json.RawMessage
			Model                   string
			Messages                []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.Unmarshal(req.Body, &r); err != nil {
			t.Fatal(err)
		}
		read := modelRead{system: readContent(r.System), tools: string(r.Tools), thinking: string(r.Thinking), model: r.Model}
		for _, m := range r.Messages {
			read.messages = append(read.messages, m.Role+" "+readContent(m.Content))
		}
		reads = append(reads, read)
	}
	return reads
}

// goesOn tells whether next had the model read what prev did, then more:
// what its cache holds of prev.
func goesOn(prev, next modelRead, n int) bool {
	return next.system == prev.system && next.tools == prev.tools && next.thinking == prev.thinking && next.model == prev.model &&
		len(prev.messages) >= n && len(next.messages) > n && slices.Equal(next.messages[:n], prev.messages[:n])
}

// readContent is content as the model reads it: a string is one text
// block, and where Claude Code marks the cache is not what is read.
func readContent(raw json.RawMessage) string {
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		var text string
		_ = json.Unmarshal(raw, &text)
		encoded, _ := json.Marshal(text)
		blocks = []map[string]json.RawMessage{{"type": json.RawMessage(`"text"`), "text": encoded}}
	}
	for _, b := range blocks {
		delete(b, "cache_control")
	}
	out, _ := json.Marshal(blocks)
	return string(out)
}
