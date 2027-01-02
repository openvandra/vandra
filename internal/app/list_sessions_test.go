package app

import (
	"context"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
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
		Uri: a.sessionURI("c"), ActiveMs: 5,
		// No policy overrides, compaction history or queue were stored for this session.
		Compactions: &apppb.CompactStatus{
			Mode: "inherit", Enabled: proto.Bool(true),
			CompactedBefore: proto.Bool(false), Count: proto.Uint32(0),
		},
	}
	if !proto.Equal(got.GetSessions()[0], want) || got.GetSessions()[1].GetId() != "a" {
		t.Fatalf("listed %v", got)
	}
	// A title edit does not change activity.
	put(&apppb.Session{Id: "a", Title: "Renamed"})
	if got := listSessions(t, a, 1); !got.GetPartial() || len(got.GetSessions()) != 1 || got.GetSessions()[0].GetTitle() != "Newer" {
		t.Fatalf("limited %v", got)
	}
}

type windowAgent struct{ listAgent }

func (windowAgent) ContextWindows(_ context.Context, entries []*apppb.PluginContextWindow) ([]int64, error) {
	windows := make([]int64, len(entries))
	for i, e := range entries {
		windows[i] = e.GetProviderWindow()
		if windows[i] == 0 {
			windows[i] = e.GetCatalogWindow()
		}
	}
	return windows, nil
}

func TestListSessionsUsesAgentWindowsOnlyForCurrentPrompts(t *testing.T) {
	a := New(Offered{ID: "m", Name: "M", Agent: windowAgent{}})
	srv := openState(a, memStore())
	a.learnBridgeWindow("bridge", "large", 400_000)
	err := srv.Update(t.Context(), func(tx state.Tx) error {
		if err := tx.Put(providers, "bridge", mustMarshal(&apppb.Provider{Id: "bridge", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE})); err != nil {
			return err
		}
		for _, s := range []*apppb.Session{
			{Id: "a", Native: "a", Agent: "m", Model: "large", Provider: "bridge"},
			{Id: "b", Native: "b", Agent: "m", Model: "small"},
			{Id: "c", Native: "c", Agent: "m", Model: "small", CompactedMs: 5},
		} {
			if err := tx.Put(sessions, s.Id, mustMarshal(s)); err != nil {
				return err
			}
			u := &apppb.SessionUsage{Context: 20_000, ContextMs: 5, Window: 200_000, EstimatedWindow: true}
			if err := tx.Put(usage, pastID("m", s.Native), mustMarshal(u)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got := listSessions(t, a, 0).GetSessions()
	if len(got) != 3 || got[2].ContextTokens != nil || got[2].ContextWindow != nil || got[2].ContextPercent != nil || got[1].GetContextPercent() != 10 || got[0].GetContextWindow() != 400_000 || got[0].GetContextPercent() != 5 {
		t.Fatalf("sessions: %v", got)
	}
}

func TestArchivedSessionListingOptInAndCursor(t *testing.T) {
	a := New()
	srv := openState(a, memStore())
	if err := srv.Update(t.Context(), func(tx state.Tx) error {
		for _, s := range []*apppb.Session{{Id: "active", CreatedMs: 1}, {Id: "archived", CreatedMs: 2, Unlisted: true}} {
			if err := tx.Put(sessions, s.Id, mustMarshal(s)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := listSessions(t, a, 0); len(got.Sessions) != 1 || got.Sessions[0].GetArchived() {
		t.Fatalf("default: %v", got)
	}
	query := func(q *apppb.ListSessions) (*apppb.ListedSessions, error) {
		b, err := (sessionLister{a}).Query(t.Context(), keywire.Peer{}, mustMarshal(q))
		out := new(apppb.ListedSessions)
		if err == nil {
			err = proto.Unmarshal(b, out)
		}
		return out, err
	}
	if got, err := query(&apppb.ListSessions{Archived: true}); err != nil || len(got.Sessions) != 1 || !got.Sessions[0].GetArchived() {
		t.Fatalf("archived only: %v %v", got, err)
	}
	first, err := query(&apppb.ListSessions{IncludeArchived: true, Limit: 1})
	if err != nil || len(first.Sessions) != 1 || !first.Sessions[0].GetArchived() || first.Sessions[0].GetUri() == "" || first.NextCursor == "" {
		t.Fatalf("archived: %v %v", first, err)
	}
	if _, err := query(&apppb.ListSessions{Cursor: first.NextCursor}); err == nil {
		t.Fatal("changed filter accepted")
	}
	if _, err := query(&apppb.ListSessions{IncludeArchived: true, Archived: true, Cursor: first.NextCursor}); err == nil {
		t.Fatal("changed archive filter accepted")
	}
	next, err := query(&apppb.ListSessions{IncludeArchived: true, Cursor: first.NextCursor, Limit: 1})
	if err != nil || len(next.Sessions) != 1 || next.Sessions[0].Id != "active" {
		t.Fatalf("next: %v %v", next, err)
	}
	if got, err := query(&apppb.ListSessions{IncludeArchived: true, Limit: 10000}); err != nil || len(got.Sessions) != 2 {
		t.Fatalf("limit: %v %v", got, err)
	}
}
