package app

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"sync"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Keep a bounded window of committed deltas. The log can trail a tool call,
// so a recent accepted update must be available before its result is indexed.
type uiKey struct {
	session, surface string
	epoch            [16]byte
}
type uiStreams struct {
	mu     sync.Mutex
	recent map[uiKey]string
	order  []uiKey
}

func encodeUIBatch(messages []map[string]any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(messages); err != nil {
		return "", err
	}
	return string(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))), nil
}

// Encoded basic streams always start with '['. Keep reports distinct from
// missing or deleted cards across both live and cold history lookups.
const reportBase = "report"

func uiHasCreate(messages []map[string]any) bool {
	for _, m := range messages {
		if m["createSurface"] != nil {
			return true
		}
	}
	return false
}

func uiReset(p uiToolPayload) bool {
	return len(p.CatalogMessages) > 0 || len(p.Messages) > 0 && (p.Messages[0]["createSurface"] != nil || p.Messages[0]["deleteSurface"] != nil)
}

// A complete create replaces any prior generation. Only a live Basic card
// can accept a delta. Never promote a standalone historical delta to a base.
func uiLineage(prior string, p uiToolPayload) (string, error) {
	if len(p.CatalogMessages) > 0 {
		return reportBase, nil
	}
	if len(p.Messages) == 0 {
		return prior, invalid("empty card stream")
	}
	start := -1
	live := prior != ""
	for i, m := range p.Messages {
		switch {
		case m["createSurface"] != nil:
			start, live = i, true
		case m["deleteSurface"] != nil:
			live = false
		case !live:
			return prior, invalid("missing card base, send a new createSurface")
		case start < 0 && prior == reportBase:
			return prior, invalid("cannot update a data card, send a new createSurface")
		}
	}
	if !live {
		return "", nil
	}
	if start >= 0 {
		return encodeUIBatch(p.Messages)
	}
	batch, err := encodeUIBatch(p.Messages)
	if err != nil {
		return prior, err
	}
	return prior[:len(prior)-1] + "," + batch[1:], nil
}

func (a *App) foldUI(ctx context.Context, session string, out *uiToolOutput) error {
	p := out.A2UI
	key := uiKey{session: session, surface: p.SurfaceID}
	var head, start uint64
	if a.transcripts != nil {
		page, err := a.transcripts.readLog(ctx, transcript(session), math.MaxUint64, 0, 0)
		if err != nil {
			return err
		}
		key.epoch, head, start = page.Epoch, page.Head, page.Start
	}
	streams := &a.uiStreams
	streams.mu.Lock()
	prior, known := streams.recent[key]
	streams.mu.Unlock()
	if !known && !uiReset(p) && head > start {
		// Read outside the cache lock. A concurrent commit takes priority below.
		prior = a.previousUI(ctx, key, start, head)
	}
	streams.mu.Lock()
	defer streams.mu.Unlock()
	if latest, ok := streams.recent[key]; ok {
		prior = latest
	}
	batch, err := uiLineage(prior, p)
	if err != nil {
		return err
	}
	if batch != "" && batch != reportBase && !uiReset(p) {
		merged, err := validateShowUI(batch, out.hint)
		if err != nil {
			return invalid("card update rejected: " + err.Error())
		}
		out.Text = merged.Text
		if _, err = boundUIResult(out); err != nil {
			return err
		}
	}
	if streams.recent == nil {
		streams.recent = make(map[uiKey]string)
	}
	if _, present := streams.recent[key]; !present {
		if len(streams.order) >= 256 {
			delete(streams.recent, streams.order[0])
			streams.order = streams.order[1:]
		}
		streams.order = append(streams.order, key)
	}
	streams.recent[key] = batch
	return nil
}

// On a cold cache, recover recent successful results from the same epoch.
// Never use raw prompts or unrelated JSON tool results as card state.
func (a *App) previousUI(ctx context.Context, key uiKey, start, head uint64) string {
	calls := uiCalls{}
	prior := ""
	from := max(start, head-min(head, uint64(maxReadLimit)))
	for from < head {
		page, err := a.transcripts.readLog(ctx, transcript(key.session), from, int(head-from), 256<<10)
		if err != nil || page.Epoch != key.epoch || len(page.Entries) == 0 {
			return ""
		}
		for _, b := range page.Entries {
			from++
			var it apppb.Item
			if proto.Unmarshal(b, &it) != nil {
				continue
			}
			if call := it.GetToolCall(); call != nil {
				calls.note(call)
				continue
			}
			r := it.GetToolResult()
			if r == nil || !calls[r.CallId] || r.Error || r.Running {
				continue
			}
			var out uiToolOutput
			if json.Unmarshal([]byte(r.Output), &out) != nil || out.A2UI.SurfaceID != key.surface || out.A2UI.Version != "1.0" {
				continue
			}
			batch, err := uiLineage(prior, out.A2UI)
			if err != nil {
				continue
			}
			if batch != "" && batch != reportBase {
				if _, err = validateShowUI(batch, ""); err != nil {
					continue
				}
			}
			prior = batch
		}
	}
	return prior
}
