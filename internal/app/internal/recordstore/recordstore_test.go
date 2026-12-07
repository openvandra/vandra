package recordstore

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
)

func heads(t *testing.T, s bridge.RecordStore) []*apppb.BridgeRecord {
	t.Helper()
	got, err := s.Recall(context.Background(), &apppb.BridgeRecall{})
	if err != nil {
		t.Fatal(err)
	}
	return got.GetRecords()
}

func keep(t *testing.T, s bridge.RecordStore, session string, offset int64, data string, head bool) {
	t.Helper()
	rec := &apppb.BridgeRecord{Session: session, Offset: offset, Data: []byte(data)}
	if head {
		rec.Size, rec.State = offset+int64(len(data)), []byte("state")
	}
	if err := s.Keep(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
}

// A session keeps an engine's records of a conversation as given, piece
// by piece, a bounded number of them, the least recently kept going
// first; a record a piece went missing from is of no use, and goes; and
// all go with the session.
func TestStoreKeepsRecordsWithinBoundsAndDropsThemWithTheSession(t *testing.T) {
	root := t.TempDir()
	store := &Store{Root: root}
	s := store.For("session-a", "claude", "conversation")
	keep(t, s, "record", 0, "one\n", false)
	keep(t, s, "record", 4, "two\n", true)
	if h := heads(t, s); len(h) != 1 || h[0].GetSize() != 8 || string(h[0].GetState()) != "state" {
		t.Fatalf("heads: %v", h)
	}
	got, err := s.Recall(context.Background(), &apppb.BridgeRecall{Session: "record", Piece: 1})
	if err != nil || len(got.GetRecords()) != 1 || string(got.GetRecords()[0].GetData()) != "two\n" || got.GetRecords()[0].GetOffset() != 4 {
		t.Fatalf("piece: %v, %v", got, err)
	}
	// Another conversation's are apart from it.
	if h := heads(t, store.For("session-a", "claude", "another conversation")); len(h) != 0 {
		t.Fatalf("another conversation's heads: %v", h)
	}
	keep(t, s, "record", 20, "gap\n", true)
	if h := heads(t, s); len(h) != 0 {
		t.Fatalf("a record with a gap kept: %v", h)
	}
	for i := range bridge.MaxRecordHeads + 2 {
		keep(t, s, fmt.Sprint("record-", i), 0, "line\n", true)
	}
	h := heads(t, s)
	if len(h) != bridge.MaxRecordHeads || h[0].GetSession() != fmt.Sprint("record-", bridge.MaxRecordHeads+1) {
		t.Fatalf("%d heads, first %v", len(h), h[0])
	}
	// What a later process finds is what was kept.
	if h := heads(t, (&Store{Root: root}).For("session-a", "claude", "conversation")); len(h) != bridge.MaxRecordHeads {
		t.Fatalf("%d heads after a restart", len(h))
	}
	store.Drop("session-a")
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("left after the session: %v, %v", entries, err)
	}
}
