package pi

import (
	"bytes"
	"encoding/json"
	"io"
	"os"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// compactingID is the live item of a compaction under way; it gives
	// way to the compaction's own once pi has written it.
	compactingID = "compacting"
	// compactionTail bounds the end of a session file read for the
	// compaction just written, its summary within.
	compactionTail = 4 << 20
)

// compaction shows a compaction under way, as pi starts one on its own
// when the context fills, or as asked; once it ends, the summary, under
// the id its entry in the session file gives it, or why it did not.
func (t *turn) compaction(r record) {
	if r.Type == "compaction_start" {
		_ = t.out.Live(app.Live{Item: &apppb.Item{Id: compactingID, Kind: &apppb.Item_Compaction{Compaction: &apppb.Compaction{}}}})
		return
	}
	var e struct {
		Result *struct {
			Summary   string `json:"summary"`
			FirstKept string `json:"firstKeptEntryId"`
		} `json:"result"`
		Aborted      bool   `json:"aborted"`
		ErrorMessage string `json:"errorMessage"`
	}
	if json.Unmarshal(r.raw, &e) != nil {
		return
	}
	switch {
	case e.Result != nil:
		if id := lastCompaction(t.path, e.Result.FirstKept); id != "" {
			item := &apppb.Item{Id: "e" + id, Kind: &apppb.Item_Compaction{Compaction: &apppb.Compaction{Summary: truncate(e.Result.Summary, maxText)}}}
			_ = t.out.Live(app.Live{Item: item, Replaces: compactingID})
		}
	case e.Aborted:
		_ = t.out.Live(app.Live{Item: notice(compactingID, "Compaction stopped", false)})
	default:
		_ = t.out.Live(app.Live{Item: notice(compactingID, "Compaction failed: "+e.ErrorMessage, true)})
	}
}

// lastCompaction is the id of the latest compaction in the session file at
// path that kept the entries from firstKept on, or "" if none is near its
// end.
func lastCompaction(path, firstKept string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	from := max(0, st.Size()-compactionTail)
	b := make([]byte, st.Size()-from)
	if _, err := f.ReadAt(b, from); err != nil && err != io.EOF {
		return ""
	}
	for len(b) > 0 {
		i := bytes.LastIndexByte(bytes.TrimRight(b, "\n"), '\n')
		line := b[i+1:]
		b = b[:max(i, 0)]
		var c struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			FirstKept string `json:"firstKeptEntryId"`
		}
		if json.Unmarshal(line, &c) == nil && c.Type == "compaction" && c.FirstKept == firstKept {
			return c.ID
		}
		if i < 0 {
			break
		}
	}
	return ""
}
