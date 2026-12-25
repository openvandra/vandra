package app

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/keywire/go/state/sqlitestore"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"
)

// benchStores runs bench over each kind of store: in memory, and SQLite
// as a Node opens it, syncing each commit.
func benchStores(b *testing.B, bench func(*testing.B, state.Store)) {
	b.Run("mem", func(b *testing.B) { bench(b, memStore()) })
	b.Run("sqlite", func(b *testing.B) {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(b.TempDir(), "node.db")+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)")
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { _ = db.Close() })
		store, err := sqlitestore.Open(b.Context(), db, sqlitestore.Options{})
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { _ = store.Close() })
		bench(b, store)
	})
}

// benchSession is a session as a busy one stands: background tasks,
// subagents and asks, a few KB in all.
func benchSession() *apppb.Session {
	s := &apppb.Session{Id: sid, Title: "Refactor the transport layer onto the new framing", Agent: "gate",
		Cwd: "/home/user/src/project", Permission: "default", Model: "opus", Effort: "high", Turns: 42,
		LastTurn: outcome(apppb.TurnStatus_TURN_STATUS_COMPLETED, "")}
	for i := range 8 {
		s.Background = append(s.Background, &apppb.BackgroundTask{Task: fmt.Sprint("task-", i), Call: fmt.Sprint("call-", i),
			Title: "go test ./internal/... -run TestSomethingLongerThanUsual -count=1", SinceMs: int64(i)})
		s.Subagents = append(s.Subagents, &apppb.Subagent{Call: fmt.Sprint("sub-", i),
			Title: "Explore the codebase for every caller of the old framing and list them", Model: "sonnet"})
		s.Asks = append(s.Asks, &apppb.Ask{Message: fmt.Sprint("ask-", i), SinceMs: int64(i),
			Target: &apppb.MessageParty{Uri: "vandra://networks/x/nodes/y/sessions/z", Title: "a session asked", Project: "/home/user/src/project"}})
	}
	return s
}

// benchSave measures writing a changed session in a transaction of its
// own, as the Node does through save.
func benchSave(b *testing.B, store state.Store, save func(state.Tx, *apppb.Session) error, change func(*apppb.Session, int)) {
	ctx := b.Context()
	srv := openState(New(), store)
	s := benchSession()
	if err := srv.Update(ctx, func(tx state.Tx) error { return save(tx, s) }); err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(proto.Size(s)), "session-bytes")
	b.ResetTimer()
	for i := range b.N {
		change(s, i)
		if err := srv.Update(ctx, func(tx state.Tx) error { return save(tx, s) }); err != nil {
			b.Fatal(err)
		}
	}
}

// putSession is saveSession as it was before it reported changes.
func putSession(tx state.Tx, s *apppb.Session) error {
	b, err := proto.Marshal(s)
	if err != nil {
		return err
	}
	return tx.Put(sessions, s.GetId(), b)
}

func activity(s *apppb.Session, i int) { s.ActiveMs = int64(i + 1) }

func retitle(s *apppb.Session, i int) { s.Title = fmt.Sprint("title ", i) }

// BenchmarkSaveSession compares saving a session that changed, without and
// with what reports a change of its settings.
func BenchmarkSaveSession(b *testing.B) {
	for _, c := range []struct {
		name   string
		save   func(state.Tx, *apppb.Session) error
		change func(*apppb.Session, int)
	}{{"put", putSession, activity}, {"diff", saveSession, activity}, {"diff-updated", saveSession, retitle}} {
		b.Run(c.name, func(b *testing.B) {
			benchStores(b, func(b *testing.B, store state.Store) { benchSave(b, store, c.save, c.change) })
		})
	}
}

// BenchmarkEmitEvent measures appending an event to a full log, which
// drops its oldest with it.
func BenchmarkEmitEvent(b *testing.B) {
	kept := eventRetention
	eventRetention.entries = 1000
	b.Cleanup(func() { eventRetention = kept })
	benchStores(b, benchEmit)
}

func benchEmit(b *testing.B, store state.Store) {
	ctx := b.Context()
	srv := openState(New(), store)
	s := benchSession()
	ended := func(tx state.Tx) error {
		e := sessionEvent(s)
		e.Payload = &apppb.Event_TurnEnded{TurnEnded: &apppb.TurnEnded{Turn: "000000000000002a", Outcome: apppb.TurnEnd_TURN_END_COMPLETED,
			Usage: &apppb.TurnUsage{Requests: 12, Input: 40000, Output: 3000, Models: []string{"opus"}}}}
		_, err := emit(tx, e)
		return err
	}
	for range eventRetention.entries {
		if err := srv.Update(ctx, ended); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for range b.N {
		if err := srv.Update(ctx, ended); err != nil {
			b.Fatal(err)
		}
	}
}
