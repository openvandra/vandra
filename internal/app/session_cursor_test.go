package app

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type listingStore struct {
	*state.MemStore
}

func (s listingStore) ReadRows(ctx context.Context, collection string, after uint64, limit, maxBytes int) (state.Page, error) {
	if collection != sessions {
		return s.MemStore.ReadRows(ctx, collection, after, limit, maxBytes)
	}
	p := state.Page{Head: 130005}
	for i := after + 1; i <= p.Head && len(p.Rows) < limit; i++ {
		id := strconv.FormatUint(i, 10)
		active := int64(0)
		switch i {
		case 1:
			id, active = sidA, 1
		case p.Head:
			id, active = sidB, 2
		case 3:
			id = "stale"
			active = 5
		case sessionPage + 1:
			p.Rows = append(p.Rows, state.Row{ID: "stale", Version: i, Deleted: true})
			continue
		}
		p.Rows = append(p.Rows, state.Row{ID: id, Version: i, Data: mustMarshal(&apppb.Session{Id: id, CreatedMs: active})})
	}
	p.More = len(p.Rows) > 0 && p.Rows[len(p.Rows)-1].Version < p.Head
	return p, nil
}

func TestSessionListTruncatesAndDropsSupersededRanks(t *testing.T) {
	a := New()
	srv := openState(a, listingStore{memStore()})
	if err := srv.Update(t.Context(), func(tx state.Tx) error {
		for _, id := range []string{sidA, sidB} {
			if err := tx.Put(sessions, id, mustMarshal(&apppb.Session{Id: id})); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cursor := ""
	for _, id := range []string{sidB, sidA} {
		b, err := (sessionLister{a}).Query(t.Context(), keywire.Peer{}, mustMarshal(&apppb.ListSessions{Limit: 1, Cursor: cursor}))
		var out apppb.ListedSessions
		if err != nil || proto.Unmarshal(b, &out) != nil || !out.GetTruncated() || out.GetNextCursor() == "" || len(out.GetSessions()) != 1 || out.GetSessions()[0].GetId() != id {
			t.Fatalf("page %v: %v", &out, err)
		}
		cursor = out.GetNextCursor()
	}
}

func TestSessionListTokenIsolation(t *testing.T) {
	f := newFixture(t)
	f.tempProject()
	f.tempProject()
	token, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	other, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	first := func(token string) string {
		code, out := f.api(loopback, token, "session.list", `{"limit":1}`)
		cursor, _ := out["nextCursor"].(string)
		if code != 200 || cursor == "" {
			t.Fatalf("first: %d %v", code, out)
		}
		return cursor
	}
	cursor := first(token)
	for range 100 {
		first(other)
	}
	args := `{"cursor":"` + cursor + `"}`
	if code, out := f.api(loopback, token, "session.list", args); code != 200 || len(out["sessions"].([]any)) != 1 {
		t.Fatalf("evicted: %d %v", code, out)
	}
	f.must("token.revoke", &apppb.RevokeToken{Id: kept.GetId()})
	if code, out := f.api(loopback, token, "session.list", args); code != 401 || out["sessions"] != nil {
		t.Fatalf("revoked: %d %v", code, out)
	}
}

func TestSessionListRechecksRemoteRows(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	token, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	code, out := one.api(loopback, token, "session.list", `{"limit":1}`)
	cursor, _ := out["nextCursor"].(string)
	if code != 200 || cursor == "" {
		t.Fatal(out)
	}
	for _, id := range []string{sidA, sidB} {
		two.must("session.archive", &apppb.ArchiveSession{SessionId: id})
	}
	code, out = one.api(loopback, token, "session.list", `{"cursor":"`+cursor+`"}`)
	if code != 200 || out["unreachable"] == nil {
		t.Fatalf("remote change: %d %v", code, out)
	}
	for _, row := range out["sessions"].([]any) {
		if strings.Contains(row.(map[string]any)["uri"].(string), two.app.selfID()) {
			t.Fatal("archived remote session returned")
		}
	}
}

func TestSessionListMergeByteLimitAndTimeout(t *testing.T) {
	a := New()
	big := strings.Repeat("x", state.DefaultLimits().MaxQueryResult/2)
	first := &apppb.ListedSession{Id: sidA, Title: big, ActiveMs: 2}
	second := &apppb.ListedSession{Id: sidB, Title: big, ActiveMs: 1}
	saved := sessionCursor{token: "test", nodes: []sessionSource{
		{rows: []*apppb.ListedSession{first}, cursor: "a:0"},
		{node: keywire.NodeID{1}, rows: []*apppb.ListedSession{second}, cursor: "b:0"},
		{node: keywire.NodeID{2}, cursor: "offline:0"},
	}}
	fetch := func(ctx context.Context, node keywire.NodeID, args []byte) ([]byte, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > fanOutWait {
			t.Fatal("no per-node timeout")
		}
		if node[0] == 2 {
			return nil, context.DeadlineExceeded
		}
		var q apppb.ListSessions
		if proto.Unmarshal(args, &q) != nil || q.GetCursor() != "b:0" {
			t.Fatalf("lost position: %v", &q)
		}
		return proto.Marshal(&apppb.ListedSessions{Sessions: []*apppb.ListedSession{second}, PageCursor: "b:0"})
	}
	for i, id := range []string{sidA, sidB} {
		out, err := a.mergeSessions(t.Context(), saved, 2, fetch, nil)
		if err != nil || len(out.GetSessions()) != 1 || out.GetSessions()[0].GetId() != id || len(out.GetUnreachable()) != 1 || proto.Size(out) > state.DefaultLimits().MaxQueryResult {
			t.Fatalf("page %d: %v", i, err)
		}
		if i == 0 {
			saved, err = a.mergedLists.resume(out.GetNextCursor(), "test")
			if err != nil {
				t.Fatal(err)
			}
		} else if out.GetNextCursor() != "" {
			t.Fatal("extra page")
		}
	}
}

func TestSessionListAgentOrder(t *testing.T) {
	f := newFixture(t)
	_, caller := f.tempProject()
	ids := []string{uri.NewID().String(), uri.NewID().String(), uri.NewID().String()}
	if err := f.srv.Update(t.Context(), func(tx state.Tx) error {
		for i, id := range ids {
			// Startup recovery stamps non-idle sessions with a new stop time, changing their rank.
			s := &apppb.Session{Id: id, CreatedMs: int64(3 - i), Title: "match", State: apppb.SessionState_SESSION_STATE_IDLE}
			if err := tx.Put(sessions, id, mustMarshal(s)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, limit := range []string{"1", "2"} {
		cursor := ""
		var got []string
		for {
			text, err := f.app.sessionsTool(f.ctx, caller, []byte(`{"scope":"node","query":"match","limit":`+limit+`,"cursor":"`+cursor+`"}`))
			var page struct {
				Sessions   []listed
				NextCursor string
			}
			if err != nil || json.Unmarshal([]byte(text), &page) != nil || len(page.Sessions) == 0 {
				t.Fatalf("page %s: %v", text, err)
			}
			for _, r := range page.Sessions {
				got = append(got, r.URI)
			}
			cursor = page.NextCursor
			if cursor == "" || len(got) > len(ids) {
				break
			}
		}
		if len(got) != len(ids) {
			t.Fatal(got)
		}
		for i, id := range ids {
			if got[i] != f.app.sessionURI(id) {
				t.Fatal(got)
			}
		}
	}
}

func TestArchivedTokenListingKeepsScopeAndFilter(t *testing.T) {
	f := newFixture(t)
	dir, in := f.tempProject()
	_, outside := f.tempProject()
	second := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: second, Cwd: dir, Agent: "gate"})
	for _, id := range []string{in, second, outside} {
		f.must("session.archive", &apppb.ArchiveSession{SessionId: id})
	}
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Node: f.app.selfID(), Dir: dir}}}, time.Hour)
	code, out := f.api(loopback, token, "session.list", `{"include_archived":true,"limit":1}`)
	cursor, _ := out["nextCursor"].(string)
	if code != 200 || cursor == "" {
		t.Fatalf("first: %d %v", code, out)
	}
	seen := map[string]bool{}
	check := func(out map[string]any) {
		for _, row := range out["sessions"].([]any) {
			s := row.(map[string]any)
			id, _ := s["id"].(string)
			if (id != in && id != second) || seen[id] || s["archived"] != true {
				t.Fatalf("scope/archive/duplicate: %v", s)
			}
			seen[id] = true
		}
	}
	check(out)
	if code, out := f.api(loopback, token, "session.list", `{"cursor":"`+cursor+`"}`); code == 200 {
		t.Fatalf("changed filter: %v", out)
	}
	code, out = f.api(loopback, token, "session.list", `{"include_archived":true,"cursor":"`+cursor+`","limit":1}`)
	if code != 200 || len(out["sessions"].([]any)) != 1 {
		t.Fatalf("next: %d %v", code, out)
	}
	check(out)
	if len(seen) != 2 || !seen[in] || !seen[second] {
		t.Fatalf("incomplete listing: %v", seen)
	}
}
