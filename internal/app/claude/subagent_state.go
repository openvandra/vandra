package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const subagentEndBytes = 64 << 10
const maxSubagentEnds = 256

type subagentEnd struct {
	path  string
	info  os.FileInfo
	state apppb.SubagentState
}

// SubagentState reads only the child's tail, never treating an absent report
// or a living parent process as evidence that the child ended.
func (a *Agent) SubagentState(ctx context.Context, s app.SessionRef, call string) (apppb.SubagentState, error) {
	a.subagentMu.Lock()
	defer a.subagentMu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	dir := strings.TrimSuffix(a.TranscriptPath(s), ".jsonl") + string(filepath.Separator) + "subagents"
	key := dir + "\x00" + call
	end := a.subagentEnds[key]
	if end.path == "" {
		end.path = subagentOf(dir, call)
	}
	if end.path == "" {
		return 0, nil
	}
	f, err := os.Open(end.path)
	if err != nil {
		return 0, nil
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if end.info != nil && os.SameFile(info, end.info) && info.Size() == end.info.Size() && info.ModTime().Equal(end.info.ModTime()) {
		return end.state, nil
	}
	from := max(info.Size()-subagentEndBytes, 0)
	data, err := io.ReadAll(io.NewSectionReader(f, from, info.Size()-from))
	if err != nil {
		return 0, err
	}
	if from > 0 {
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	// A partial final line is still being written, so cannot establish an end.
	end.state = 0
	if len(data) > 0 && data[len(data)-1] == '\n' {
		for _, line := range bytes.Split(data, []byte("\n")) {
			var e entry
			if json.Unmarshal(line, &e) != nil || !e.Sidechain || (e.Type != "user" && e.Type != "assistant") {
				continue
			}
			end.state = 0
			items, _ := project(e, true)
			for _, it := range items {
				if it.GetInterruption() != nil {
					end.state = apppb.SubagentState_SUBAGENT_STATE_STOPPED
				}
			}
			if e.Type == "assistant" && (e.Message.StopReason == "end_turn" || e.Message.StopReason == "stop_sequence") {
				end.state = apppb.SubagentState_SUBAGENT_STATE_DONE
			}
		}
	}
	end.info = info
	if a.subagentEnds == nil || len(a.subagentEnds) >= maxSubagentEnds {
		a.subagentEnds = make(map[string]subagentEnd)
	}
	a.subagentEnds[key] = end
	return end.state, nil
}
