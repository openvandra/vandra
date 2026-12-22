package app

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

type archiveWaker struct {
	*wakes
	armed atomic.Bool
}

func (w *archiveWaker) Dormant(_ context.Context, s SessionRef) bool {
	return !w.Awake(s) && s.ID != otherSid
}

func TestArchiveUnknownDormancy(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return &wakes{gate: g} })
	create(f)
	f.reject(codeNotIdle, "session.archive", &apppb.ArchiveSession{SessionId: sid})
	if f.session(sid).Unlisted {
		t.Fatal("archived without a dormancy guarantee")
	}
}

func TestArchivedProcessCannotStart(t *testing.T) {
	f, _ := stopFixture(t)
	create(f)
	f.recorded(sid)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sid})
	f.reject(codeArchived, "process.start", &apppb.StartSession{SessionId: sid})
}

func (w *archiveWaker) Awake(s SessionRef) bool {
	// The child wakes after it was checked, while the root is checked.
	if s.ID == sid && w.armed.CompareAndSwap(true, false) {
		w.mu.Lock()
		w.awake, w.only = true, otherSid
		w.mu.Unlock()
	}
	return w.wakes.Awake(s)
}

func TestArchiveSkipsProcessThatCanWake(t *testing.T) {
	w := &archiveWaker{wakes: &wakes{}}
	f := newFixtureWith(t, func(g *gate) Agent { w.gate = g; return w })
	create(f)
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: otherSid, Cwd: t.TempDir()})
	parent := f.app.sessionURI(sid)
	f.must("session.update", &apppb.UpdateSession{SessionId: otherSid, Parent: &parent})
	err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		w.armed.Store(true)
		out, err := f.app.archiveWithin(tx, &apppb.ArchiveSession{SessionId: sid, Cascade: true}, func(*apppb.Session) error { return nil })
		if err == nil && len(out.Cascaded) != 0 {
			t.Errorf("included a waking child: %v", out.Cascaded)
		}
		return err
	})
	if err != nil || w.armed.Load() || !f.session(sid).Unlisted || f.session(otherSid).Unlisted {
		t.Fatalf("failed to preserve waking child: %v", err)
	}
	w.mu.Lock()
	w.awake = false
	w.mu.Unlock()
	f.reject(codeNotIdle, "session.archive", &apppb.ArchiveSession{SessionId: otherSid})
}
