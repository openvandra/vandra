package app

import (
	"context"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"testing"
)

func TestBrowserClipboardDoesNotReachANonViewingViewer(t *testing.T) {
	hidden := newViewer()
	hidden.put("clipboard", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Clipboard{Clipboard: "private copied text"}})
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
	active.put("clipboard", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Clipboard{Clipboard: "first copy"}})
	received := active.take()
	if len(received) != 1 || received[0].GetClipboard() != "first copy" {
		t.Fatal("active viewer missed copy")
	}
	if len(hidden.take()) != 0 {
		t.Fatal("hidden media viewer received copy")
	}
	active.put("clipboard", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Clipboard{Clipboard: "pending copy"}})
	viewing(active, false)
	if len(active.take()) != 0 {
		t.Fatal("deactivated viewer retained pending clipboard")
	}
	// Media continues while hidden; clipboard events are neither queued nor
	// replayed when the viewer becomes visible again.
	active.put("media", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Media{Media: &apppb.BrowserMedia{SendAudio: true}}})
	active.put("clipboard", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Clipboard{Clipboard: "hidden copy"}})
	viewing(active, true)
	received = active.take()
	if len(received) != 1 || !received[0].GetMedia().GetSendAudio() {
		t.Fatal("hidden media connection changed or replayed clipboard")
	}
	active.put("clipboard", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Clipboard{Clipboard: "new copy"}})
	received = active.take()
	if len(received) != 1 || received[0].GetClipboard() != "new copy" {
		t.Fatal("reactivated viewer missed new copy")
	}
	if len(hidden.take()) != 0 {
		t.Fatal("non-viewing viewer received clipboard after another viewer activated")
	}
}
