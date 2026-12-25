package transcriptcache

import (
	"bytes"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

// An index kept before Monitors were followed is read again, so that one
// still running is found, from the offset origin it had.
func TestV17IndexIsReplayedFromItsOrigin(t *testing.T) {
	x, path := open(t)
	kept := app.TranscriptHead{Epoch: []byte("epoch"), Begun: true, Items: 9, Tasks: []byte("{}"), Tailed: true, Cut: 7, Start: 3,
		Segments: []app.TranscriptSegment{{Size: 40, Probe: []byte("probe")}}}
	if err := x.Save("k", 0, kept, []app.TranscriptMark{{Item: 0}}, map[int]app.Usage{4: {Model: "m"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.w.Exec(`UPDATE transcripts SET format = 6; PRAGMA user_version = 17`); err != nil {
		t.Fatal(err)
	}
	x = reopenCache(t, x, path)
	h, ok, err := x.Head("k")
	if err != nil || !ok || !h.Reindex || h.Items != 0 || !bytes.Equal(h.Epoch, kept.Epoch) || h.Cut != 7 || h.Start != 3 ||
		len(h.Segments) != 1 || !bytes.Equal(h.Segments[0].Probe, []byte("probe")) {
		t.Fatalf("got %+v, %v, %v", h, ok, err)
	}
	if u, err := x.Usage("k", 0, 9); err != nil || len(u) != 0 {
		t.Fatalf("usage kept to be counted twice: %v, %v", u, err)
	}
}
