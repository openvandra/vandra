package fakeagent

import (
	"context"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

// binder records Bind calls of a turn that streams nothing of interest.
type binder struct {
	liveFunc
	bound []string
}

func (b *binder) Bind(native string) error {
	b.bound = append(b.bound, native)
	return nil
}

func TestForkAndHistory(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	orig := app.SessionRef{ID: "orig", Cwd: "/w"}
	b := &binder{liveFunc: func(app.Live) error { return nil }}
	if err := a.Turn(context.Background(), orig, app.Prompt{Text: "first"}, b); err != nil {
		t.Fatal(err)
	}
	orig.Native = "orig"
	fork := app.SessionRef{ID: "copy", Cwd: "/w", ForkFrom: "orig"}
	if err := a.Turn(context.Background(), fork, app.Prompt{Text: "second"}, b); err != nil {
		t.Fatal(err)
	}
	if strings.Join(b.bound, ",") != "orig,copy" {
		t.Fatalf("bound %q", b.bound)
	}
	fork.Native = "copy"
	if got := strings.Join(transcriptOf(t, a, fork), "|"); got != "user:first|agent:You said: first|user:second|agent:You said: second" {
		t.Fatalf("fork %q", got)
	}
	if got := strings.Join(transcriptOf(t, a, orig), "|"); strings.Contains(got, "second") {
		t.Fatalf("original %q", got)
	}
	past, err := a.History(context.Background(), 10)
	if err != nil || len(past) != 2 {
		t.Fatalf("history %v, %v", past, err)
	}
	for _, p := range past {
		if p.Cwd != "/w" || p.Title != "first" {
			t.Fatalf("history %v", past)
		}
	}
	if past, _ := a.History(context.Background(), 1); len(past) != 1 {
		t.Fatalf("limited %v", past)
	}
}
