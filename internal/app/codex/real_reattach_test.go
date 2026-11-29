//go:build codexreal

package codex

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// unanswered is a recorder that leaves every request waiting.
type unanswered struct {
	*recorder
	asked chan struct{}
}

func (u unanswered) Ask(ctx context.Context, req *apppb.Request) (app.Answer, error) {
	select {
	case u.asked <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return app.Answer{}, ctx.Err()
}

// A Node that stops for a while leaves Codex at a request; the next Node
// is asked it again, and the turn goes on to its end.
func TestRealTurnCarriesOnAcrossARestart(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	u := unanswered{recorder: &recorder{}, asked: make(chan struct{}, 1)}
	c, stop := context.WithCancelCause(realCtx(t))
	errc := make(chan error, 1)
	go func() { errc <- a.Turn(c, s, app.Prompt{Text: "make a file"}, u) }()
	select {
	case <-u.asked:
	case <-time.After(30 * time.Second):
		t.Fatal("never asked")
	}
	stop(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("the turn ended with %v", err)
	}
	a.Close()
	s.Native = u.bound[0]

	r := &recorder{answer: optionAllow}
	if err := a.Reattach(realCtx(t), s, r); err != nil {
		t.Fatal(err)
	}
	if len(r.asked) != 1 || !strings.Contains(r.asked[0].GetPermission().GetTitle(), "touch made-by-codex") {
		t.Fatalf("asked %v", r.asked)
	}
	if tr := strings.Join(transcript(t, a, s), "\n"); !strings.Contains(tr, "=agent:Done: make a file") {
		t.Fatalf("the turn did not finish:\n%s", tr)
	}
}

// A turn followed again is the user's to stop.
func TestRealReattachedTurnCanBeStopped(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	began := make(chan struct{}, 1)
	r := &recorder{onLive: func() {
		select {
		case began <- struct{}{}:
		default:
		}
	}}
	c, stop := context.WithCancelCause(realCtx(t))
	errc := make(chan error, 1)
	go func() { errc <- a.Turn(c, s, app.Prompt{Text: "hang"}, r) }()
	<-began
	stop(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("the turn ended with %v", err)
	}
	a.Close()
	s.Native = r.bound[0]
	c2, cancel := context.WithCancel(realCtx(t))
	time.AfterFunc(500*time.Millisecond, cancel)
	if err := a.Reattach(c2, s, &recorder{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if tr := strings.Join(transcript(t, a, s), "\n"); !strings.Contains(tr, "/interrupted=interrupted:") {
		t.Fatalf("not interrupted:\n%s", tr)
	}
}

// The thread's last turn is not one a Node never got to start.
func TestRealTurnNeverStartedIsNotFollowed(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	r := &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "again"}, r); err != nil {
		t.Fatal(err)
	}
	a.Close()
	s.Native = r.bound[0]
	if err := a.Reattach(realCtx(t), s, &recorder{}); err != nil {
		t.Fatalf("the turn that ran: %v", err)
	}
	s.Turn = "s/2"
	if err := a.Reattach(realCtx(t), s, &recorder{}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("a turn never started: %v", err)
	}
}
