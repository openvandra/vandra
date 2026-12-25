package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"

	"github.com/openvandra/vandra/internal/app"
)

// SubagentModel reads the latest model recorded in the child's bounded tail.
func (a *Agent) SubagentModel(ctx context.Context, s app.SessionRef, call string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	a.mu.Lock()
	thread := a.children[call]
	a.mu.Unlock()
	if thread == "" {
		thread = a.findChild(ctx, s, call)
	}
	if thread == "" {
		return "", ctx.Err()
	}
	path := a.TranscriptPath(app.SessionRef{Native: thread})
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
			Type    string `json:"type"`
			Payload struct {
				Model string `json:"model"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "turn_context" && len(e.Payload.Model) <= 256 && e.Payload.Model != "" {
			model = e.Payload.Model
		}
	}
	return model, ctx.Err()
}
