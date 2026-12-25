package fakeagent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// Compact streams a fixed summary as a turn and appends it to the transcript.
func (a Agent) Compact(ctx context.Context, session app.SessionRef, out app.Output) (err error) {
	if session.Native == "" {
		if err := a.begin(session, out); err != nil {
			return err
		}
		session.Native = session.ID
	}
	if err := out.Applied(); err != nil {
		return err
	}
	f, err := os.OpenFile(a.TranscriptPath(session), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	enc := json.NewEncoder(f)
	defer func() {
		if errors.Is(err, context.Canceled) {
			err = errors.Join(err, enc.Encode(line{ID: newID(), Role: "interruption"}))
		}
	}()
	l := line{ID: newID(), Role: "compaction"}
	for _, w := range strings.Fields("Summary of the conversation so far") {
		select {
		case <-ctx.Done():
		case <-time.After(a.Delay):
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if l.Text != "" {
			l.Text += " "
		}
		l.Text += w
		if err := out.Live(app.Live{Item: item(l)}); err != nil {
			return err
		}
	}
	return enc.Encode(l)
}
