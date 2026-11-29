package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// sharedGate is the gate agent with processes outside the Node running
// some of its sessions.
type sharedGate struct {
	*gate
	mu      sync.Mutex
	outside []Outside
	ended   []string
}

func (g *sharedGate) Elsewhere(context.Context) ([]Outside, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]Outside(nil), g.outside...), nil
}

func (g *sharedGate) TakeOver(_ context.Context, native string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ended = append(g.ended, native)
	g.outside = nil
	return nil
}

// waitSession waits until session id satisfies ok.
func (f *fixture) waitSession(id string, ok func(*apppb.Session) bool) *apppb.Session {
	f.t.Helper()
	for {
		if s := f.session(id); ok(s) {
			return s
		}
		if f.ctx.Err() != nil {
			f.t.Fatalf("session %s: %v", id, f.session(id))
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSessionRunElsewhereIsTakenOverBeforeItsTurns(t *testing.T) {
	shared := &sharedGate{outside: []Outside{{Native: "old", Busy: true, Terminal: true}}}
	f := newFixtureWith(t, func(g *gate) Agent { shared.gate = g; return shared })
	cwd := withPast(f)
	f.waitPast("gate:old", func(p *apppb.PastSession) bool { return p.GetElsewhere().GetBusy() })
	// The history read again keeps it shown running elsewhere.
	f.agent.setHistory([]Past{{Native: "old", Cwd: cwd, Title: "again", Updated: time.UnixMilli(2000)}}, nil)
	f.must("history.refresh", &apppb.RefreshHistory{})
	f.waitPast("gate:old", func(p *apppb.PastSession) bool { return p.GetTitle() == "again" })
	if p := f.waitPast("gate:old", func(*apppb.PastSession) bool { return true }); p.GetElsewhere() == nil {
		t.Fatal("history read again lost elsewhere")
	}

	f.must("session.create", &apppb.CreateSession{Id: sid, From: "gate:old"})
	s := f.waitSession(sid, func(s *apppb.Session) bool { return s.GetElsewhere() != nil })
	if !s.GetElsewhere().GetBusy() || !s.GetElsewhere().GetTerminal() {
		t.Fatalf("elsewhere %v", s.GetElsewhere())
	}

	f.reject("elsewhere", "session.send", &apppb.SendMessage{SessionId: sid, Text: "hi"})
	f.must("session.takeOver", &apppb.TakeOver{SessionId: sid})
	f.waitSession(sid, func(s *apppb.Session) bool { return s.GetElsewhere() == nil })
	f.waitPast("gate:old", func(p *apppb.PastSession) bool { return p.GetElsewhere() == nil })
	shared.mu.Lock()
	ended := shared.ended
	shared.mu.Unlock()
	if len(ended) != 1 || ended[0] != "old" {
		t.Fatalf("ended %v", ended)
	}
	f.reject("not_elsewhere", "session.takeOver", &apppb.TakeOver{SessionId: sid})
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "hi"})
	f.started("hi")
}

// A turn run elsewhere began when the Node first saw it busy, and stays
// begun then while it stays busy.
func TestBusyElsewhereKeepsWhenItBegan(t *testing.T) {
	a := &App{transcripts: newTranscripts(nil, nil, newFollower())}
	s := &apppb.Session{Id: "s"}
	first := a.busySince(s, &apppb.Elsewhere{Busy: true})
	if first.GetSinceMs() == 0 {
		t.Fatal("no start for a turn first seen busy")
	}
	s.Elsewhere = &apppb.Elsewhere{Busy: true, SinceMs: 5, Epoch: []byte{1}, Start: proto.Uint64(7)}
	again := a.busySince(s, &apppb.Elsewhere{Busy: true, Terminal: true})
	if again.GetSinceMs() != 5 || again.GetStart() != 7 || !again.GetTerminal() {
		t.Fatalf("busy again: %v", again)
	}
	if idle := a.busySince(s, &apppb.Elsewhere{}); idle.GetSinceMs() != 0 || idle.Start != nil {
		t.Fatalf("idle: %v", idle)
	}
}
