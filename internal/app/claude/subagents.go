package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// maxSubagentRead bounds how much of a subagent's transcript is read:
	// its end, where its latest items are.
	maxSubagentRead = 8 << 20
	// maxMeta bounds a subagent's description file.
	maxMeta = 64 << 10
)

// Subagent projects the transcript of the subagent that s's tool call call
// started: Claude Code keeps each in the session's subagents folder, with
// a description naming the call.
func (a *Agent) Subagent(ctx context.Context, s app.SessionRef, call string) ([]*apppb.Item, bool, error) {
	dir := strings.TrimSuffix(a.TranscriptPath(s), ".jsonl") + string(filepath.Separator) + "subagents"
	path := subagentOf(dir, call)
	if path == "" {
		return nil, false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, nil
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(f, 64<<10)
	if info, err := f.Stat(); err == nil && info.Size() > maxSubagentRead {
		if _, err := f.Seek(info.Size()-maxSubagentRead, io.SeekStart); err != nil {
			return nil, false, err
		}
		r.Reset(f)
		// The first line read from the middle is a part of one.
		if _, err := r.ReadSlice('\n'); err != nil && err != bufio.ErrBufferFull {
			return nil, true, nil
		}
	}
	var items []*apppb.Item
	for ctx.Err() == nil {
		line, err := readLine(r)
		if len(line) > 0 {
			var e entry
			if json.Unmarshal(line, &e) == nil {
				if got, err := project(e, true); err == nil {
					items = append(items, got...)
				}
			}
		}
		if err != nil {
			break
		}
	}
	return items, true, ctx.Err()
}

// readLine reads a whole line, however long, without its end.
func readLine(r *bufio.Reader) ([]byte, error) {
	var out []byte
	for {
		part, err := r.ReadSlice('\n')
		out = append(out, part...)
		if err != bufio.ErrBufferFull {
			return bytes.TrimSuffix(out, []byte("\n")), err
		}
	}
}

// subagentOf finds, under dir, the transcript of the subagent call
// started, by the descriptions beside the transcripts.
func subagentOf(dir, call string) string {
	found := ""
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if found != "" {
			return filepath.SkipAll
		}
		if err != nil {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() && strings.Count(rel, string(filepath.Separator)) >= maxSubagentDepth {
			return filepath.SkipDir
		}
		name := d.Name()
		if d.IsDir() || !strings.HasPrefix(name, "agent-") || !strings.HasSuffix(name, ".meta.json") {
			return nil
		}
		var meta struct {
			ToolUseID string `json:"toolUseId"`
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		b, _ := io.ReadAll(io.LimitReader(f, maxMeta))
		_ = f.Close()
		if json.Unmarshal(b, &meta) == nil && meta.ToolUseID == call {
			found = strings.TrimSuffix(p, ".meta.json") + ".jsonl"
		}
		return nil
	})
	return found
}
