package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestBrowserClipboardDoesNotReachANonViewingViewer(t *testing.T) {
	hidden := newViewer()
	hidden.put("clipboard", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Clipboard{Clipboard: &apppb.BrowserClipboard{Text: "private copied text"}}})
	for _, s := range hidden.take() {
		if _, ok := s.Kind.(*apppb.BrowserScreen_Clipboard); ok {
			t.Fatal("non-viewing viewer received clipboard data")
		}
	}
}

func TestBrowserClipboardViewingChangesDoNotReplayOrLeavePendingText(t *testing.T) {
	active, hidden := newViewer(), newViewer()
	tab := &tab{viewers: map[*viewer]struct{}{active: {}, hidden: {}}}
	viewing := func(v *viewer, on bool) {
		t.Helper()
		if err := tab.input(context.Background(), v, &apppb.BrowserInput{Kind: &apppb.BrowserInput_Viewing{Viewing: on}}); err != nil {
			t.Fatal(err)
		}
	}
	viewing(active, true)
	active.put("clipboard", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Clipboard{Clipboard: &apppb.BrowserClipboard{Text: "first copy"}}})
	received := active.take()
	if len(received) != 1 || received[0].GetClipboard().GetText() != "first copy" {
		t.Fatal("active viewer missed copy")
	}
	if len(hidden.take()) != 0 {
		t.Fatal("hidden media viewer received copy")
	}
	active.put("clipboard", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Clipboard{Clipboard: &apppb.BrowserClipboard{Text: "pending copy"}}})
	viewing(active, false)
	if len(active.take()) != 0 {
		t.Fatal("deactivated viewer retained pending clipboard")
	}
	// Media continues while hidden; clipboard events are neither queued nor
	// replayed when the viewer becomes visible again.
	active.put("media", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Media{Media: &apppb.BrowserMedia{SendAudio: true}}})
	active.put("clipboard", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Clipboard{Clipboard: &apppb.BrowserClipboard{Text: "hidden copy"}}})
	viewing(active, true)
	received = active.take()
	if len(received) != 1 || !received[0].GetMedia().GetSendAudio() {
		t.Fatal("hidden media connection changed or replayed clipboard")
	}
	active.put("clipboard", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Clipboard{Clipboard: &apppb.BrowserClipboard{Text: "new copy"}}})
	received = active.take()
	if len(received) != 1 || received[0].GetClipboard().GetText() != "new copy" {
		t.Fatal("reactivated viewer missed new copy")
	}
	if len(hidden.take()) != 0 {
		t.Fatal("non-viewing viewer received clipboard after another viewer activated")
	}
}

func TestBrowserClipboardIsReadOnlyByTheViewerThatCopied(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Browser = t.TempDir() })
	copier, other := newViewer(), newViewer()
	copier.device, other.device = member.Key, keywire.Key{99}
	copier.setViewing(true)
	other.setViewing(true)
	f.app.browse.mu.Lock()
	f.app.browse.tabs["t"] = &tab{viewers: map[*viewer]struct{}{copier: {}, other: {}}}
	f.app.browse.mu.Unlock()
	picture := bytes.Repeat([]byte{7}, clipboardPart+10)
	_, generation := copier.viewingVersion()
	offered := copier.offer(browser.Clip{Text: "t", HTML: "<b>t</b>", PNG: picture}, generation)
	if offered.GetId() == 0 || offered.GetPngSize() != uint32(len(picture)) {
		t.Fatalf("offered %v", offered)
	}
	read := func(peer keywire.Peer, id uint64, typ string, offset uint32) ([]byte, error) {
		args, _ := proto.Marshal(&apppb.BrowserClipboardRead{Tab: "t", Id: id, Type: typ, Offset: offset})
		data, err := browserClipboardReader{f.app.browse}.Query(f.ctx, peer, args)
		if err != nil {
			return nil, err
		}
		var out apppb.BrowserClipboardData
		if err := proto.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		return out.GetData(), nil
	}
	first, err := read(member, offered.GetId(), "image/png", 0)
	if err != nil || len(first) != clipboardPart {
		t.Fatalf("first part %d: %v", len(first), err)
	}
	rest, err := read(member, offered.GetId(), "image/png", clipboardPart)
	if err != nil || !bytes.Equal(append(first, rest...), picture) {
		t.Fatalf("rest %d: %v", len(rest), err)
	}
	_, err = read(keywire.Peer{Role: keywire.RoleMember, Key: keywire.Key{99}}, offered.GetId(), "text/html", 0)
	refusedAs(t, "forbidden", err)
	_, err = read(member, offered.GetId()+1, "text/html", 0)
	refusedAs(t, "forbidden", err)
	_, err = read(member, offered.GetId(), "text/plain", 0)
	refusedAs(t, "invalid", err)
	_, err = read(keywire.Peer{Role: keywire.RoleGuest, Key: member.Key, Guest: &keywire.GuestPeer{}}, offered.GetId(), "text/html", 0)
	refusedAs(t, "forbidden", err)
	copier.mu.Lock()
	expired := copier.copied
	copier.mu.Unlock()
	expired.expiry.Reset(0)
	for deadline := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
		copier.mu.Lock()
		gone := copier.copied == nil
		copier.mu.Unlock()
		if gone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("an expired copy stayed")
		}
	}
	_, err = read(member, offered.GetId(), "text/html", 0)
	refusedAs(t, "forbidden", err)
	// Once it stops viewing, even looking again does not give it back.
	offered = copier.offer(browser.Clip{Text: "t", HTML: "<b>t</b>"}, generation)
	copier.setViewing(false)
	copier.setViewing(true)
	_, err = read(member, offered.GetId(), "text/html", 0)
	refusedAs(t, "forbidden", err)
	// A copy finished after the viewing changed keeps no formats.
	if stale := copier.offer(browser.Clip{Text: "t", HTML: "<b>t</b>"}, generation); stale.GetId() != 0 {
		t.Fatal("offered a copy to a viewing generation that ended")
	}
}

func TestBrowserPasteIsBoundedPerFormat(t *testing.T) {
	v := newViewer()
	part := func(id uint64, typ string, size int, last bool) (browser.Clip, bool, error) {
		return v.pastePart(&apppb.BrowserClipboardPart{Id: id, Type: typ, Data: bytes.Repeat([]byte{'x'}, size), Last: last})
	}
	if _, _, err := part(1, "text/plain", 3, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := part(1, "text/html", 2, false); err != nil {
		t.Fatal(err)
	}
	clip, done, err := part(1, "image/png", 1, true)
	if err != nil || !done || clip.Text != "xxx" || clip.HTML != "xx" || len(clip.PNG) != 1 {
		t.Fatalf("pasted %+v %v: %v", clip, done, err)
	}
	// A part of another paste than the one under way ends it.
	_, _, _ = part(2, "text/plain", 5, false)
	if _, _, err := part(3, "text/plain", 1, true); err == nil {
		t.Fatal("took a part of another paste")
	}
	if clip, _, _ := part(3, "text/plain", 1, true); clip.Text != "x" {
		t.Fatalf("pasted %q", clip.Text)
	}
	// Nor does one under way survive the viewer's looking away.
	v.setViewing(true)
	_, _, _ = part(6, "text/plain", 5, false)
	v.setViewing(false)
	if v.pasting != nil {
		t.Fatal("kept a paste once not viewing")
	}
	for _, bad := range []struct {
		typ  string
		size int
	}{{"application/octet-stream", 1}, {"image/png", clipboardPart + 1}} {
		if _, _, err := part(4, bad.typ, bad.size, true); err == nil {
			t.Fatalf("took a %s part of %d bytes", bad.typ, bad.size)
		}
	}
	var err2 error
	for range (8<<20)/clipboardPart + 1 {
		if _, _, err2 = part(5, "image/png", clipboardPart, false); err2 != nil {
			break
		}
	}
	refusedAs(t, "invalid", err2)
	if v.pasting != nil {
		t.Fatal("kept a paste past its limit")
	}
}

// A client of before clipboard formats pastes plain text in field 14: it
// is dropped, and its view goes on.
func TestBrowserInputOfAnEarlierClientIsDropped(t *testing.T) {
	old := protowire.AppendString(protowire.AppendTag(nil, 14, protowire.BytesType), "pasted\x80")
	var in apppb.BrowserInput
	if err := proto.Unmarshal(old, &in); err != nil {
		t.Fatal(err)
	}
	if err := (&tab{}).input(context.Background(), newViewer(), &in); err != nil {
		t.Fatalf("an earlier client's paste ended its view: %v", err)
	}
}

// Paste shortcuts never reach the page: they would paste the browser's
// own clipboard. A viewer's paste comes as a clipboard input.
func TestBrowserPasteKeysAreDropped(t *testing.T) {
	page := &tab{} // with no page: a key that reached it would panic
	for _, key := range []*apppb.BrowserKey{
		{Type: "down", Key: "v", Code: "KeyV", Modifiers: browser.Ctrl},
		{Type: "up", Key: "V", Code: "KeyV", Modifiers: browser.Meta | browser.Shift},
		{Type: "down", Key: "Insert", Code: "Insert", Modifiers: browser.Shift},
	} {
		if err := page.input(context.Background(), newViewer(), &apppb.BrowserInput{Kind: &apppb.BrowserInput_Key{Key: key}}); err != nil {
			t.Fatal(err)
		}
	}
}

// A viewer that goes leaves nothing behind: not its copy, its copy's
// expiry, nor a paste under way.
func TestBrowserClipboardGoesWithItsViewer(t *testing.T) {
	dir := t.TempDir()
	if from := os.Getenv("VANDRA_TEST_BROWSER_DIR"); from != "" {
		if err := os.Symlink(filepath.Join(from, "chrome"), filepath.Join(dir, "chrome")); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := browser.Find(dir); !ok {
		t.Skip("no Chromium-based browser")
	}
	startsBrowsers(t)
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Browser = dir })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	site := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer site.Close()
	row, err := f.app.browse.open(ctx, site.URL)
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.app.browse.tab(row.GetId())
	if err != nil {
		t.Fatal(err)
	}
	v := newViewer()
	v.setViewing(true)
	page.mu.Lock()
	page.viewers[v] = struct{}{}
	page.mu.Unlock()
	_, generation := v.viewingVersion()
	v.offer(browser.Clip{Text: "t", PNG: make([]byte, 1<<20)}, generation)
	if _, _, err := v.pastePart(&apppb.BrowserClipboardPart{Id: 1, Type: "image/png", Data: make([]byte, clipboardPart)}); err != nil {
		t.Fatal(err)
	}
	v.mu.Lock()
	copied := v.copied
	v.mu.Unlock()
	page.unwatch(ctx, v)
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.copied != nil || v.pasting != nil {
		t.Fatal("a viewer that went kept its clipboard")
	}
	if copied.expiry.Stop() {
		t.Fatal("its copy's expiry still holds it")
	}
}

// A copy that finishes after its viewer went, its query let through just
// before, is not kept for it.
func TestBrowserClipboardIsNotKeptForAViewerGone(t *testing.T) {
	v := newViewer()
	v.setViewing(true)
	_, generation := v.viewingVersion()
	v.leave()
	if offered := v.offer(browser.Clip{Text: "t", HTML: "<b>t</b>"}, generation); offered.GetId() != 0 {
		t.Fatal("offered a copy to a viewer gone")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.copied != nil {
		t.Fatal("kept a copy for a viewer gone")
	}
}
