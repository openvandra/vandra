package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestTranscriptFindAcrossPages(t *testing.T) {
	ag := jsonAgent{listAgent{dir: t.TempDir()}}
	a := New(Offered{ID: "gate", Name: "Gate", Agent: ag})
	srv := openState(a, memStore())
	if err := srv.Update(t.Context(), func(tx state.Tx) error {
		return saveSession(tx, &apppb.Session{Id: sid, Agent: "gate"})
	}); err != nil {
		t.Fatal(err)
	}
	var lines strings.Builder
	for i := range scanPage + 2 {
		fmt.Fprintf(&lines, "{\"id\":\"item-%d\",\"text\":\"Alpha ALPHA Σ\"}\n", i)
	}
	if err := os.WriteFile(ag.Transcript(SessionRef{ID: sid}).Path, []byte(lines.String()), 0600); err != nil {
		t.Fatal(err)
	}
	find := func(ctx context.Context, text string, index uint64, item string) (*apppb.TranscriptMatch, error) {
		b, err := (transcriptFind{a}).Query(ctx, keywire.Peer{}, mustMarshal(&apppb.TranscriptFind{Session: sid, Text: text, Index: index, Item: item}))
		if err != nil {
			return nil, err
		}
		var got apppb.TranscriptMatch
		return &got, proto.Unmarshal(b, &got)
	}
	const total = 2 * (scanPage + 2)
	got, err := find(t.Context(), "alpha", total-1, "")
	if err != nil || got.Total != total || got.Item != fmt.Sprintf("item-%d", scanPage+1) || got.Offset != scanPage+1 || got.Occurrence != 1 || got.Index != total-1 {
		t.Fatalf("match %v, %v", got, err)
	}
	if got, err := find(t.Context(), "alpha", total, ""); err != nil || got.Total != total || got.Item != "" {
		t.Fatalf("past end %v, %v", got, err)
	}
	if _, err := find(t.Context(), strings.Repeat("a", maxSearchText+1), 0, ""); err == nil {
		t.Fatal("accepted oversized query")
	}
	last := fmt.Sprintf("item-%d", scanPage+1)
	if got, err := find(t.Context(), "alpha", 0, last); err != nil || got.Item != last || got.Index != total-2 || got.Occurrence != 0 || got.Total != total {
		t.Fatalf("latest snippet %v, %v", got, err)
	}
	if got, err := find(t.Context(), "alpha", 1, "removed"); err != nil || got.Item != "item-0" || got.Index != 1 || got.Occurrence != 1 {
		t.Fatalf("missing snippet %v, %v", got, err)
	}
	if _, err := find(t.Context(), "alpha", 0, strings.Repeat("x", maxItemID+1)); err == nil {
		t.Fatal("accepted oversized item")
	}
	if got, err := find(t.Context(), "ς", 0, last); err != nil || got.Total != scanPage+2 || got.Item != last {
		t.Fatalf("case folded snippet %v, %v", got, err)
	}
	for _, id := range []string{last, "stream"} {
		a.liveLogs.put(sid, nil, &apppb.Item{Id: id, Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: "alpha"}}}, "")
	}
	if got, err := find(t.Context(), "alpha", total, ""); err != nil || got.Total != total+1 || got.Item != "stream" || got.Offset != scanPage+2 {
		t.Fatalf("live and recorded overlap %v, %v", got, err)
	}
	a.liveLogs.put(sid, nil, &apppb.Item{Id: "stream", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: "alpha alpha"}}}, "")
	if got, err := find(t.Context(), "alpha", total-1, ""); err != nil || got.Total != total+2 || got.Item != last || got.Occurrence != 1 {
		t.Fatalf("growing reply moved the selected mention %v, %v", got, err)
	}
	// A reply before the selected one acquires another mention.
	a.liveLogs.put(sid, nil, &apppb.Item{Id: "later", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: "alpha alpha"}}}, "")
	a.liveLogs.put(sid, nil, &apppb.Item{Id: "stream", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: "alpha alpha alpha"}}}, "")
	anchor := &apppb.TranscriptFind{Session: sid, Text: "alpha", Item: "later", Occurrence: 1}
	b, err := (transcriptFind{a}).Query(t.Context(), keywire.Peer{}, mustMarshal(anchor))
	if err != nil {
		t.Fatal(err)
	}
	var selected apppb.TranscriptMatch
	if err := proto.Unmarshal(b, &selected); err != nil || selected.Item != "later" || selected.Index != total+4 || selected.Occurrence != 1 {
		t.Fatalf("following the second mention: %v, %v", &selected, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := find(ctx, "alpha", 0, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled search: %v", err)
	}
}

func TestTranscriptFindStopsAtFork(t *testing.T) {
	ag := jsonAgent{listAgent{dir: t.TempDir()}}
	a := New(Offered{ID: "gate", Name: "Gate", Agent: ag})
	srv := openState(a, memStore())
	cut := fmt.Sprintf("item-%d", scanPage)
	if err := srv.Update(t.Context(), func(tx state.Tx) error {
		return saveSession(tx, &apppb.Session{Id: sid, Agent: "gate", ForkFrom: "original", ForkAt: cut})
	}); err != nil {
		t.Fatal(err)
	}
	var lines strings.Builder
	for i := range scanPage + 1 {
		fmt.Fprintf(&lines, "{\"id\":\"item-%d\",\"text\":\"kept\"}\n", i)
	}
	lines.WriteString("{\"id\":\"removed\",\"text\":\"kept discarded\"}\n")
	if err := os.WriteFile(ag.Transcript(SessionRef{ID: sid}).Path, []byte(lines.String()), 0600); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"kept", "discarded", "kept"} {
		b, err := (transcriptFind{a}).Query(t.Context(), keywire.Peer{}, mustMarshal(&apppb.TranscriptFind{Session: sid, Text: text, Index: scanPage}))
		if err != nil {
			t.Fatal(err)
		}
		var got apppb.TranscriptMatch
		if err := proto.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if text == "kept" && (got.Total != scanPage+1 || got.Item != cut || got.Offset != scanPage) || text == "discarded" && got.Total != 0 {
			t.Fatalf("%s: %v", text, &got)
		}
	}
}

func BenchmarkTranscriptFindRefresh(b *testing.B) {
	ag := jsonAgent{listAgent{dir: b.TempDir()}}
	a := New(Offered{ID: "gate", Name: "Gate", Agent: ag})
	srv := openState(a, memStore())
	if err := srv.Update(b.Context(), func(tx state.Tx) error { return saveSession(tx, &apppb.Session{Id: sid, Agent: "gate"}) }); err != nil {
		b.Fatal(err)
	}
	appendBench(b, ag, 0, benchLines)
	req := mustMarshal(&apppb.TranscriptFind{Session: sid, Text: "absent"})
	q := transcriptFind{a}
	if _, err := q.Query(b.Context(), keywire.Peer{}, req); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := q.Query(b.Context(), keywire.Peer{}, req); err != nil {
			b.Fatal(err)
		}
	}
}
