package app

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// holder signals each turn it starts and ends it when released.
type holder struct {
	listAgent
	started chan struct{}
	release chan struct{}
}

func (h *holder) Turn(ctx context.Context, _ SessionRef, _ Prompt, _ Output) error {
	h.started <- struct{}{}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-h.release:
		return nil
	}
}

func benchApp(b *testing.B) (*state.State, *App, *holder) {
	b.Helper()
	h := &holder{listAgent: listAgent{dir: b.TempDir()}, started: make(chan struct{}), release: make(chan struct{})}
	a := New(Offered{ID: "gate", Name: "Gate", Agent: h})
	a.queueLimit = testQueueRoom
	srv := openState(a, memStore())
	go func() { _ = a.Run(b.Context()) }()
	run(b, srv, a, "session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Title: "t", Cwd: b.TempDir()})
	return srv, a, h
}

func run(b *testing.B, srv *state.State, a *App, name string, m proto.Message) {
	payload, _ := proto.Marshal(m)
	h := a.commands()[name]
	if err := srv.Update(b.Context(), func(tx state.Tx) error {
		return h(b.Context(), state.Call{Payload: payload, Tx: tx})
	}); err != nil {
		b.Fatal(err)
	}
}

func benchState(b *testing.B, srv *state.State) *apppb.Session {
	var s *apppb.Session
	if err := srv.Update(b.Context(), func(tx state.Tx) (err error) {
		s, err = loadSession(tx, sid)
		return err
	}); err != nil {
		b.Fatal(err)
	}
	return s
}

func benchQueue(b *testing.B, srv *state.State) []*apppb.QueuedMessage {
	var out []*apppb.QueuedMessage
	if err := srv.Update(b.Context(), func(tx state.Tx) error {
		q, err := loadQueue(tx, sid)
		if err == nil {
			out, err = q.entries()
		}
		return err
	}); err != nil {
		b.Fatal(err)
	}
	return out
}

// BenchmarkSubmitToStart measures the time from a message sent to an idle
// session to its agent starting the turn.
func BenchmarkSubmitToStart(b *testing.B) {
	srv, a, h := benchApp(b)
	for b.Loop() {
		run(b, srv, a, "session.send", send("go"))
		<-h.started
		b.StopTimer()
		h.release <- struct{}{}
		for benchState(b, srv).GetState() != apppb.SessionState_SESSION_STATE_IDLE {
			runtime.Gosched()
		}
		b.StartTimer()
	}
}

// BenchmarkEnqueue measures queueing a 1 KiB message behind a running
// turn, with the queue between empty and full.
func BenchmarkEnqueue(b *testing.B) {
	srv, a, h := benchApp(b)
	run(b, srv, a, "session.send", send("hold"))
	<-h.started
	text := strings.Repeat("x", 1<<10)
	n := 0
	for b.Loop() {
		run(b, srv, a, "session.send", send(text))
		if n++; n == testQueueRoom.entries {
			b.StopTimer()
			for _, q := range benchQueue(b, srv) {
				run(b, srv, a, "queue.remove", &apppb.Unqueue{SessionId: sid, Id: q.GetId()})
			}
			n = 0
			b.StartTimer()
		}
	}
}
