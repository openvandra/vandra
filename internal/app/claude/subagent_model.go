package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/openvandra/vandra/internal/app"
)

// SubagentModel reads the latest model recorded in the child's bounded tail.
func (a *Agent) SubagentModel(ctx context.Context, s app.SessionRef, call string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir := strings.TrimSuffix(a.TranscriptPath(s), ".jsonl") + string(filepath.Separator) + "subagents"
	path := subagentOf(dir, call)
	f, err := os.Open(path)
	if err != nil {
		return "", nil
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	from := max(info.Size()-maxSubagentRead, 0)
	data, err := io.ReadAll(io.NewSectionReader(f, from, info.Size()-from))
	if err != nil {
		return "", err
	}
	if from > 0 {
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	model := ""
	for _, line := range bytes.Split(data, []byte("\n")) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		var e struct {
			Type      string `json:"type"`
			Sidechain bool   `json:"isSidechain"`
			Message   struct {
				Model string `json:"model"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "assistant" && e.Sidechain && len(e.Message.Model) <= 256 && e.Message.Model != "" && e.Message.Model != "<synthetic>" {
			model = e.Message.Model
		}
	}
	return model, ctx.Err()
}
