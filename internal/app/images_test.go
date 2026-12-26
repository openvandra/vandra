package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// pictureLine is the gate's transcript text for images.
func pictureLine(images ...[]byte) string {
	var parts []string
	for _, b := range images {
		parts = append(parts, base64.StdEncoding.EncodeToString(b))
	}
	return strings.Join(parts, ",")
}

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// script is not a picture, though it says it is an image.
var script = []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)

// picture streams a result with a picture and a script, replaces it with
// one with two pictures, and, once released, writes that to the transcript.
func (g *gate) picture(ctx context.Context, s SessionRef, n int64, emit func(Live) error) error {
	first := &apppb.Item{Id: fmt.Sprint("p", n), Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{
		Images: []*apppb.Image{{Data: g.pictures[0]}, {Data: script}},
	}}}
	if err := emit(Live{Item: first}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-g.release:
		if err != nil {
			return err
		}
	}
	second := &apppb.Item{Id: fmt.Sprint("i", n), Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{
		Images: []*apppb.Image{{Data: g.pictures[1]}, {Data: g.pictures[2]}},
	}}}
	if err := emit(Live{Item: second, Replaces: first.GetId()}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-g.release:
		if err != nil {
			return err
		}
	}
	return g.write(s, "result", second.GetId(), pictureLine(g.pictures[1], g.pictures[2]))
}

// blobsOf returns the blob names of the images in entries.
func blobsOf(t *testing.T, entries ...[]byte) []string {
	t.Helper()
	var out []string
	for _, e := range entries {
		it := &apppb.Item{}
		if err := proto.Unmarshal(e, it); err != nil {
			t.Fatal(err)
		}
		for _, im := range images(it) {
			out = append(out, im.GetBlob())
		}
	}
	return out
}

// readBlob reads blob name.
func (f *fixture) readBlob(name string) ([]byte, bool) {
	f.t.Helper()
	{
		b, ok, err := f.app.ReadBlob(f.ctx, keywire.Peer{}, name, nil)
		if err != nil {
			f.t.Fatal(err)
		}
		return b, ok
	}
}

func TestImagesAreServedLiveThenFromTheTranscript(t *testing.T) {
	f := newFixture(t)
	f.agent.pictures = [][]byte{pngOf(t, 3, 2), pngOf(t, 4, 5), pngOf(t, 6, 7)}
	create(f)
	f.must("session.send", send("picture"))
	f.started("picture")
	for len(f.live(sid)) == 0 && f.ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	// The script is dropped; the picture is described and its bytes kept
	// out of the row.
	equal(t, f.live(sid), fmt.Sprintf("result:[image/png 3x2 %d true 0]", len(f.agent.pictures[0])))
	first := blobsOf(t, f.liveEntries(sid)...)[0]
	if b, ok := f.readBlob(first); !ok || !bytes.Equal(b, f.agent.pictures[0]) {
		t.Fatalf("live image: %v", ok)
	}

	f.agent.release <- nil
	for !strings.Contains(strings.Join(f.live(sid), ""), "4x5") && f.ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if _, ok := f.readBlob(first); ok {
		t.Fatal("a replaced item's image is still kept")
	}
	second := blobsOf(t, f.liveEntries(sid)...)
	if b, ok := f.readBlob(second[1]); !ok || !bytes.Equal(b, f.agent.pictures[2]) {
		t.Fatalf("second live image: %v", ok)
	}

	f.agent.release <- nil
	f.waitIdle(sid)
	if _, ok := f.readBlob(second[1]); ok {
		t.Fatal("a finished turn's live image is still kept")
	}
	page, err := f.app.transcripts.ReadLog(f.ctx, keywire.Peer{}, transcript(sid), 0, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, render(t, page.Entries...), "user:picture",
		fmt.Sprintf("result:[image/png 4x5 %d true 0][image/png 6x7 %d true 0]", len(f.agent.pictures[1]), len(f.agent.pictures[2])))
	for i, name := range blobsOf(t, page.Entries...) {
		if b, ok := f.readBlob(name); !ok || !bytes.Equal(b, f.agent.pictures[i+1]) {
			t.Fatalf("transcript image %d: %v", i, ok)
		}
	}
}

func TestImageBlobsOfAnotherEpochOrPlaceAreNotFound(t *testing.T) {
	f := newFixture(t)
	create(f)
	pic := pngOf(t, 2, 2)
	s := SessionRef{ID: sid}
	if err := f.agent.write(s, "result", "i", pictureLine(pic)); err != nil {
		t.Fatal(err)
	}
	page, err := f.app.transcripts.ReadLog(f.ctx, keywire.Peer{}, transcript(sid), 0, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	name := blobsOf(t, page.Entries...)[0]
	if _, ok := f.readBlob(name); !ok {
		t.Fatal("image not found")
	}
	session, rest, _ := strings.Cut(strings.TrimPrefix(name, imagePrefix), "/")
	epoch, _, _ := strings.Cut(rest, "/")
	for _, other := range []string{
		imageBlob(session, []byte("other"), 0, 0),
		imagePrefix + session + "/" + epoch + "/1/0",
		imagePrefix + session + "/" + epoch + "/0/1",
		imagePrefix + session + "/" + epoch + "/0/-1",
		imagePrefix + session + "/" + epoch + "/x/0",
		imagePrefix + "nosession/" + epoch + "/0/0",
		imagePrefix + session + "/live/0/i",
	} {
		if _, ok := f.readBlob(other); ok {
			t.Errorf("%s was found", other)
		}
	}
}

func TestLargeImagesAreServed(t *testing.T) {
	// Writing 20 MB, reading it twice and indexing it take most of a
	// fixture's usual life, and more with the race detector on a busy
	// machine. The app lives longer here, and each step has a limit of its
	// own instead, so that one that grows slow still fails.
	was := fixtureLife
	fixtureLife = 30 * time.Second
	t.Cleanup(func() { fixtureLife = was })
	const limit = 5 * time.Second
	timed := func(what string, step func()) {
		t.Helper()
		began := time.Now()
		step()
		if took := time.Since(began); took > limit {
			t.Errorf("%s took %v, over %v", what, took, limit)
		}
	}
	f := newFixture(t)
	create(f)
	big := append(pngOf(t, 1, 1), make([]byte, 20<<20)...)
	if err := f.agent.write(SessionRef{ID: sid}, "result", "i", pictureLine(big)); err != nil {
		t.Fatal(err)
	}
	var page state.LogPage
	timed("reading the transcript", func() {
		var err error
		if page, err = f.app.transcripts.ReadLog(f.ctx, keywire.Peer{}, transcript(sid), 0, 100, 1<<20); err != nil {
			t.Fatal(err)
		}
	})
	equal(t, render(t, page.Entries...), fmt.Sprintf("result:[image/png 1x1 %d true 0]", len(big)))
	name := blobsOf(t, page.Entries...)[0]
	timed("reading the image", func() {
		if b, ok := f.readBlob(name); !ok || !bytes.Equal(b, big) {
			t.Fatalf("large image: %v", ok)
		}
	})
	timed("stopping the app", f.stop)
}

func TestImagesOfAnItemAreBounded(t *testing.T) {
	pic := pngOf(t, 1, 1)
	r := &apppb.ToolResult{}
	for range maxImages + 1 {
		r.Images = append(r.Images, &apppb.Image{Data: pic})
	}
	it := &apppb.Item{Kind: &apppb.Item_ToolResult{ToolResult: r}}
	nameImages(it, func(n int) string { return fmt.Sprint(n) }, nil)
	if len(r.Images) != maxImages {
		t.Fatalf("%d images kept", len(r.Images))
	}
}

func TestLiveImagesOfATurnAreBounded(t *testing.T) {
	a, tn := &App{}, &turn{}
	mb := make([]byte, 1<<20)
	for i := range maxLiveImages >> 20 {
		if !a.keepLive(tn, "a", fmt.Sprint(i), mb) {
			t.Fatalf("refused image %d, within the bound", i)
		}
	}
	if a.keepLive(tn, "b", "past", []byte{1}) {
		t.Fatal("kept an image past the bound")
	}
	a.dropLive(tn, "a")
	if !a.keepLive(tn, "b", "past", []byte{1}) {
		t.Fatal("dropped images still count")
	}
}
