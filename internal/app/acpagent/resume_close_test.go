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

func TestCompactionUsesLatestModelChoices(t *testing.T) {
	for _, change := range []string{"added", "removed"} {
		t.Run(change, func(t *testing.T) {
			listed := change == "added"
			next, s, dir := resumeWithRemovedModel(t)
			if !listed {
				// Start with a listed choice and remove it before the first chat.
				s.Model = "other"
			}
			if err := next.CompactWith(ctx(t), s, &output{}, "/compact"); err != nil {
				t.Fatal(err)
			}
			next.Update(acp.SessionNotification{SessionID: s.Native, Update: acp.SessionUpdate{
				SessionUpdate: acp.UpdateConfig,
				ConfigOptions: []acp.ConfigOption{{ID: "model", CurrentValue: []byte(`"gone"`), Options: acp.ConfigValues{{Value: "gone"}}}},
			}})
			err := next.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{})
			want := 3
			if !listed {
				want = 2
				if !errors.Is(err, app.ErrModelUnavailable) {
					t.Fatalf("removed choice accepted: %v", err)
				}
			} else if err != nil {
				t.Fatalf("newly listed choice rejected: %v", err)
			}
			if _, _, n := readFakeSession(t, dir, s.Native); n != want {
				t.Fatalf("listed=%v: native turns=%d, want %d", listed, n, want)
			}
		})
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
