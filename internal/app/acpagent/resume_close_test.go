package acpagent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/internal/fakeacp"
)

func TestRemovedModelClosesDespiteTurnCancellation(t *testing.T) {
	o := fakeacp.Options{Dir: t.TempDir(), Models: []string{"gone"}}
	first := fake(t, o)
	first.ModelOption = "model"
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "gone"}
	out := &output{}
	if err := first.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err != nil {
		t.Fatal(err)
	}
	s.Native = out.bound
	first.Close()
	o.Models = []string{"other"}
	next := fake(t, o)
	next.ModelOption, next.CheckResumedModel = "model", true
	run, cancel := context.WithCancel(ctx(t))
	defer cancel()
	next.Setup = func(_ acp.SessionSetup, fresh bool) {
		if !fresh {
			cancel()
		}
	}
	if err := next.Turn(run, s, app.Prompt{Text: "two"}, &output{}); !errors.Is(err, app.ErrModelUnavailable) {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(o.Dir, "closed.log"))
	if err != nil || strings.TrimSpace(string(b)) != s.Native {
		t.Fatalf("close did not finish before rejection: %q, %v", b, err)
	}
}
