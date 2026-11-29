package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/prices"
	"google.golang.org/protobuf/proto"
)

// Lines are projected together but must land in order, each request with
// the model the lines before it named, across the batches a long
// transcript is read in.
func TestTranscriptIndexesManyBatchesInOrder(t *testing.T) {
	a := modelAgent{listAgent{dir: t.TempDir()}}
	tr := newTranscripts(sessionsOf(a), func() *prices.Prices { return prices.Embedded }, newFollower())
	var lines strings.Builder
	const n = 3*batchLines + 7
	for i := range n {
		if i%3 == 0 {
			fmt.Fprintf(&lines, "model=m%d\n", i)
		}
		fmt.Fprintf(&lines, "use:r%d:1\n", i)
	}
	lines.WriteString("use:unfinished:1")
	if err := os.WriteFile(a.Transcript(SessionRef{ID: sid}).Path, []byte(lines.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	var got int
	for got < n {
		page, err := tr.ReadLog(context.Background(), keywire.Peer{}, transcript(sid), uint64(got), 500, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if page.Head != n {
			t.Fatalf("head %d, want %d", page.Head, n)
		}
		for _, e := range page.Entries {
			it := &apppb.Item{}
			if err := proto.Unmarshal(e, it); err != nil {
				t.Fatal(err)
			}
			if want := fmt.Sprintf("usage:r%d", got); it.GetId() != want {
				t.Fatalf("item %d is %s, want %s", got, it.GetId(), want)
			}
			if want := fmt.Sprintf("m%d", got-got%3); it.GetUsage().GetModel() != want {
				t.Fatalf("item %d ran on %q, want %q", got, it.GetUsage().GetModel(), want)
			}
			got++
		}
	}
}
