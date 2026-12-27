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

func resumeWithRemovedModel(t *testing.T) (*Agent, app.SessionRef, string) {
	t.Helper()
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
	return next, s, o.Dir
}

func TestCompactionResumesWithRemovedChatModel(t *testing.T) {
	next, s, dir := resumeWithRemovedModel(t)
	out := &output{}
	if err := next.CompactWith(ctx(t), s, out, "/compact"); err != nil {
		t.Fatalf("compaction rejected: %v", err)
	}
	if out.applied {
		t.Fatal("compaction applied chat settings")
	}
	if err := next.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); !errors.Is(err, app.ErrModelUnavailable) {
		t.Fatalf("chat with removed model: %v", err)
	}
	if _, _, n := readFakeSession(t, dir, s.Native); n != 2 {
		t.Fatalf("native turns=%d, want initial prompt and compaction", n)
	}
}

func TestRemovedModelClosesDespiteTurnCancellation(t *testing.T) {
	next, s, dir := resumeWithRemovedModel(t)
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
	b, err := os.ReadFile(filepath.Join(dir, "closed.log"))
	if err != nil || strings.TrimSpace(string(b)) != s.Native {
		t.Fatalf("close did not finish before rejection: %q, %v", b, err)
	}
}
