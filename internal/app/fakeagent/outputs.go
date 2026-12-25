package fakeagent

import (
	"context"
	"os"
	"path/filepath"

	"github.com/openvandra/vandra/internal/app"
)

// OutputPath is where the agent keeps what background command task
// prints: "<task>.output" in Dir's folder "tasks".
func (a Agent) OutputPath(task string) string {
	return filepath.Join(a.Dir, "tasks", task+".output")
}

// CommandOutput reads what OutputPath holds.
func (a Agent) CommandOutput(_ context.Context, _ app.SessionRef, task string, at int64, limit int) (app.Printed, bool, error) {
	b, err := os.ReadFile(a.OutputPath(task))
	if err != nil {
		return app.Printed{}, false, nil
	}
	size := int64(len(b))
	if at < 0 {
		at = size - int64(limit)
	}
	at = max(0, min(size, at))
	end := min(size, at+int64(limit))
	return app.Printed{Data: b[at:end], At: at, Size: size}, true, nil
}
