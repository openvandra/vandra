package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func isArchiveCommand(name string) bool {
	return name == "session.archive" || name == "session.archiveLeaf" || name == "session.archiveReviewed"
}

type closingWaker struct {
	*wakes
	closing chan struct{}
	resume  chan struct{}
}

func (w *closingWaker) Close() {
	close(w.closing)
	<-w.resume
}

func (w *closingWaker) Dormant(_ context.Context, s SessionRef) bool {
	return !w.Awake(s)
}

func TestArchiveDuringWakerClose(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g })
	create(f)
	w := &closingWaker{wakes: &wakes{gate: f.agent}, closing: make(chan struct{}), resume: make(chan struct{})}
	f.app.offerAgent(f.ctx, Offered{ID: "other", Name: "Other", Agent: w}, "", true)
	resume := sync.OnceFunc(func() { close(w.resume) })
	defer resume()
	f.must("session.create", &apppb.CreateSession{Agent: "other", Id: otherSid, Cwd: t.TempDir()})
	parent := f.app.sessionURI(sid)
	f.must("session.update", &apppb.UpdateSession{SessionId: otherSid, Parent: &parent})
	f.app.withdrawAgent(f.ctx, "other")
	select {
	case <-w.closing:
	case <-f.ctx.Done():
		t.Fatal("retired agent did not enter Close")
	}
	// The process woke before its notification reached the Node.
	w.mu.Lock()
	w.awake = true
	w.mu.Unlock()
	child := &apppb.ArchiveSession{SessionId: otherSid}
	var rejection *state.Rejection
	if err := f.do("session.archive", child); !errors.As(err, &rejection) || rejection.Code != codeNotIdle {
		t.Errorf("direct archive during Close: got %v, want not_idle", err)
	}
	f.app.offerAgent(f.ctx, Offered{ID: "other", Name: "Other", Agent: f.agent}, "", false)
	f.reject(codeNotIdle, "session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: otherSid, CancelOnly: true})
	out, err := f.app.archive(f.ctx, &archiveRequest{id: sid, cascade: true})
	if err == nil && (len(out.Cascaded) != 0 || len(out.Kept) != 1 || out.Kept[0].Id != otherSid) {
		t.Errorf("unexpected result during Close: %v", out)
	}
	if err != nil || !f.session(sid).Unlisted || f.session(otherSid).Unlisted {
		t.Fatalf("expected only the parent archived during Close: %v", err)
	}
	resume()
	f.eventually("archive after Close", func() bool { return f.do("session.archive", child) == nil })
}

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
	err := f.do("session.archive", &apppb.ArchiveSession{SessionId: sid})
	var rejection *state.Rejection
	if !errors.As(err, &rejection) || rejection.Code != codeNotIdle || !strings.Contains(rejection.Message, "Update the plugin") {
		t.Fatalf("missing plugin upgrade guidance: %v", err)
	}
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
	w.armed.Store(true)
	out, err := f.app.archive(f.ctx, &archiveRequest{id: sid, cascade: true})
	if err == nil && (len(out.Cascaded) != 0 || len(out.Kept) != 1 || out.Kept[0].Id != otherSid) {
		t.Errorf("unexpected result for waking child: %v", out)
	}
	if err != nil || w.armed.Load() || !f.session(sid).Unlisted || f.session(otherSid).Unlisted {
		t.Fatalf("failed to preserve waking child: %v", err)
	}
	w.mu.Lock()
	w.awake = false
	w.mu.Unlock()
	f.reject(codeNotIdle, "session.archive", &apppb.ArchiveSession{SessionId: otherSid})
}
