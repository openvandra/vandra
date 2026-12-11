package app

import (
	"context"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func listSessions(t *testing.T, a *App, limit uint32) *apppb.ListedSessions {
	t.Helper()
	args, _ := proto.Marshal(&apppb.ListSessions{Limit: limit})
	b, err := sessionLister{a}.Query(context.Background(), keywire.Peer{Role: keywire.RoleOwner}, args)
	if err != nil {
		t.Fatal(err)
	}
	var out apppb.ListedSessions
	if err := proto.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return &out
}

func TestListSessionsGivesTheLatestListedWithoutWhatWasSaid(t *testing.T) {
	a := New()
	srv := openState(a, memStore())
	put := func(s *apppb.Session) {
		t.Helper()
		data, _ := proto.Marshal(s)
		if err := srv.Update(context.Background(), func(tx state.Tx) error { return tx.Put(sessions, s.GetId(), data) }); err != nil {
			t.Fatal(err)
		}
	}
	put(&apppb.Session{Id: "a", Title: "Older", Agent: "claude", Cwd: "/work/a", State: apppb.SessionState_SESSION_STATE_IDLE})
	put(&apppb.Session{Id: "b", Title: "Closed", Unlisted: true})
	put(&apppb.Session{Id: "c", Title: "Newer", Agent: "codex", Model: "m", Effort: "high",
		State: apppb.SessionState_SESSION_STATE_RUNNING, CreatedMs: 5})

	got := listSessions(t, a, 0)
	if got.GetPartial() || len(got.GetSessions()) != 2 {
		t.Fatalf("listed %v", got)
	}
	want := &apppb.ListedSession{Id: "c", Title: "Newer", Agent: "codex", Model: "m", Effort: "high", State: apppb.SessionState_SESSION_STATE_RUNNING, CreatedMs: 5,
		Uri: a.sessionURI("c"), ActiveMs: 5}
	if !proto.Equal(got.GetSessions()[0], want) || got.GetSessions()[1].GetId() != "a" {
		t.Fatalf("listed %v", got)
	}
	// A change brings a session to the front.
	put(&apppb.Session{Id: "a", Title: "Renamed"})
	if got := listSessions(t, a, 1); !got.GetPartial() || len(got.GetSessions()) != 1 || got.GetSessions()[0].GetTitle() != "Renamed" {
		t.Fatalf("limited %v", got)
	}
}
