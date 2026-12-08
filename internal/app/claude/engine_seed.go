package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
	"github.com/Bowl42/vandra/internal/apppb"
)

// seeding is a run to start from its caller's own Claude Code record.
type seeding struct {
	// path is the copy of the caller's record the run forks, its own,
	// removed once the run has read it.
	path string
	in   bridgeconv.Input
	// tokens is the context the caller's model last read, as its record
	// says.
	tokens int64
}

// seedFrom readies a run of turn to go on from where the calling session,
// a Claude Code's, recorded its conversation: its transcript from the last
// compaction to what the model said last, copied as written. ok is false
// where there is no such record, or the requester added more than a
// message since.
func (a *Agent) seedFrom(ctx context.Context, caller app.BridgeCaller, conv *bridgeconv.Conversation, turn *apppb.BridgeTurn, dir string) (seeding, bool) {
	if caller.Seed == nil {
		return seeding{}, false
	}
	probe := *conv
	if _, _, ok := probe.Seed(turn); !ok {
		return seeding{}, false
	}
	seed, err := caller.Seed(ctx)
	if err != nil || seed.GetAgent() != "claude" {
		return seeding{}, false
	}
	record, session, tokens := cutRecord(seed.GetRecord(), seed.GetWhole())
	// The session's own conversation, which its subagents and side
	// requests are not: only where it ends as turn's does.
	if record == nil || lastSaid(record) != turnSaid(turn) {
		return seeding{}, false
	}
	// Read by this machine's Claude Code as its own: taken only as a
	// record given back is, else the conversation is told.
	if err := validSeed(record, session); err != nil {
		slog.Warn("bridge seed refused", "agent", "claude", "error", err)
		return seeding{}, false
	}
	// Each run's copy its own, as two may fork one caller's at once:
	// Claude Code resumes a record by its path as well as by its id.
	path := filepath.Join(dir, "seed.jsonl")
	err = os.WriteFile(path, record, 0o600)
	if err != nil {
		return seeding{}, false
	}
	_, in, _ := conv.Seed(turn)
	return seeding{path: path, in: in, tokens: tokens}, true
}

// cutRecord is the part of a Claude Code transcript a run goes on from:
// from its last compaction, or its start where whole, to the end of the
// last line the model said; with the session it is of and the context
// the model then read. Nil where there is none.
func cutRecord(b []byte, whole bool) (record []byte, session string, tokens int64) {
	start, end := -1, -1
	if whole {
		start = 0
	}
	for off := 0; off < len(b); {
		nl := bytes.IndexByte(b[off:], '\n')
		if nl < 0 {
			break
		}
		var line struct {
			Type      string `json:"type"`
			Subtype   string `json:"subtype"`
			SessionID string `json:"sessionId"`
			Message   struct {
				Usage struct {
					Input       int64 `json:"input_tokens"`
					CacheCreate int64 `json:"cache_creation_input_tokens"`
					CacheRead   int64 `json:"cache_read_input_tokens"`
					Output      int64 `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(b[off:off+nl], &line) == nil {
			switch {
			case line.Type == "system" && line.Subtype == "compact_boundary":
				start, end, tokens = off, -1, 0
			case line.Type == "assistant" && start >= 0:
				end, session = off+nl+1, line.SessionID
				u := line.Message.Usage
				tokens = u.Input + u.CacheCreate + u.CacheRead + u.Output
			}
		}
		off += nl + 1
	}
	if start < 0 || end < 0 || !isUUID(session) {
		return nil, "", 0
	}
	return b[start:end], session, tokens
}

// lastSaid is what the model said last in a Claude Code record: the text,
// or thinking, of its last block.
func lastSaid(record []byte) string {
	said := ""
	for line := range bytes.Lines(record) {
		var entry struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &entry) != nil || entry.Type != "assistant" {
			continue
		}
		var text string
		if json.Unmarshal(entry.Message.Content, &text) == nil {
			said = text
			continue
		}
		var blocks []struct{ Type, Text, Thinking string }
		_ = json.Unmarshal(entry.Message.Content, &blocks)
		for _, b := range blocks {
			switch b.Type {
			case "text":
				said = b.Text
			case "thinking":
				said = b.Thinking
			}
		}
	}
	return said
}

// turnSaid is what the model said last in turn, as lastSaid tells it.
func turnSaid(turn *apppb.BridgeTurn) string {
	items := turn.GetItems()
	for i := len(items) - 1; i >= 0; i-- {
		switch k := items[i].GetKind().(type) {
		case *apppb.BridgeItem_Assistant:
			return k.Assistant
		case *apppb.BridgeItem_Thinking:
			return k.Thinking.GetText()
		}
	}
	return ""
}
