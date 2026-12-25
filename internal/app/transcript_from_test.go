package app

import (
	"fmt"
	"os"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A conversation opens, and reads back, as many items as fit the bytes
// asked for, and always at least one, however large; read back under an
// epoch the transcript has left, it is told so.
func TestTranscriptFromBytes(t *testing.T) {
	ag := jsonAgent{listAgent{dir: t.TempDir()}}
	a := New(Offered{ID: "gate", Name: "Gate", Agent: ag})
	srv := openState(a, memStore())
	if err := srv.Update(t.Context(), func(tx state.Tx) error {
		return saveSession(tx, &apppb.Session{Id: sid, Agent: "gate"})
	}); err != nil {
		t.Fatal(err)
	}
	// Items 0 to 5, items 2 and 5 of 100 kB.
	big := strings.Repeat("x", 100_000)
	lines := fmt.Sprintf(`{"id":"a","text":"a"}
{"id":"b","text":"b"}
{"id":"c","text":"%s"}
{"id":"d","text":"d"}
{"id":"e","text":"e"}
{"id":"f","text":"%s"}
`, big, big)
	if err := os.WriteFile(ag.Transcript(SessionRef{ID: sid}).Path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	from := func(n uint64) uint64 {
		t.Helper()
		args, _ := proto.Marshal(&apppb.TranscriptFrom{Session: sid, Bytes: n})
		b, err := transcriptFrom{a}.Query(t.Context(), keywire.Peer{}, args)
		if err != nil {
			t.Fatal(err)
		}
		var p apppb.TranscriptPlace
		if err := proto.Unmarshal(b, &p); err != nil {
			t.Fatal(err)
		}
		return p.GetOffset()
	}
	for _, c := range []struct{ bytes, want uint64 }{
		{1, 5},       // the last item alone, larger than asked
		{100_100, 3}, // the last and the small ones before the next large
		{300_000, 0}, // all of it
		{1 << 40, 0}, // asked past the bound
	} {
		if got := from(c.bytes); got != c.want {
			t.Errorf("from %d bytes: offset %d, want %d", c.bytes, got, c.want)
		}
	}
	var head apppb.TranscriptPlace
	b, _ := transcriptFrom{a}.Query(t.Context(), keywire.Peer{}, mustMarshal(&apppb.TranscriptFrom{Session: sid, Bytes: 1}))
	if err := proto.Unmarshal(b, &head); err != nil {
		t.Fatal(err)
	}
	back := func(epoch []byte, before, n uint64) (uint64, error) {
		t.Helper()
		b, err := transcriptBack{a}.Query(t.Context(), keywire.Peer{}, mustMarshal(&apppb.TranscriptBack{Session: sid, Epoch: epoch, Before: before, Bytes: n}))
		if err != nil {
			return 0, err
		}
		var p apppb.TranscriptPlace
		err = proto.Unmarshal(b, &p)
		return p.GetOffset(), err
	}
	for _, c := range []struct{ before, bytes, want uint64 }{
		{5, 1, 4},       // the one just before alone
		{3, 1, 2},       // larger than asked
		{5, 50, 3},      // the small ones, not the large before them
		{3, 1 << 40, 0}, // back to the start
	} {
		if got, err := back(head.GetEpoch(), c.before, c.bytes); err != nil || got != c.want {
			t.Errorf("back from %d by %d bytes: offset %d, %v; want %d", c.before, c.bytes, got, err, c.want)
		}
	}
	if _, err := back(make([]byte, 16), 5, 1); rejected(err) != "stale" {
		t.Fatalf("read back under another epoch: %v", err)
	}
}

// Finding where to open reads little more than it was asked for, even
// where many small items follow large ones.
func TestTranscriptFromReadsWithinItsBytes(t *testing.T) {
	const large, small = 1024, 1000
	size := func(o uint64) int {
		if o < large {
			return 512 << 10
		}
		return 10
	}
	head := state.LogPage{Head: large + small}
	most := 0
	read := func(from uint64, limit, maxBytes int) (state.LogPage, error) {
		p := head
		n := 0
		for o := from; o < head.Head && len(p.Entries) < limit; o++ {
			if len(p.Entries) > 0 && n+size(o) > maxBytes {
				break
			}
			p.Entries = append(p.Entries, make([]byte, size(o)))
			n += size(o)
		}
		most = max(most, n)
		return p, nil
	}
	const budget = 256 << 10
	at, err := placeBack(read, head, head.Head, budget)
	if err != nil || at != large {
		t.Fatalf("placed at %d, %v; want %d", at, err, large)
	}
	if most > budget+512<<10 {
		t.Fatalf("a read brought %d bytes for %d asked", most, budget)
	}
}
