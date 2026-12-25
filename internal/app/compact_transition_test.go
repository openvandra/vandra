package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestCompactStatusPublishedOnceAtDispatch(t *testing.T) {
	f, g := newCompactFixture(t)
	f.must("session.send", send("working"))
	f.started("working")
	f.must("session.compact", compactNow())
	g.release <- errors.New("failed")
	f.waitIdle(sid)
	f.stop()
	before, _ := f.feed(nil)
	f.must("session.send", send("after"))
	events, _ := f.feed(nil)
	var statuses []*apppb.SessionStatus
	for _, e := range events[len(before):] {
		if status := e.GetSessionStatus(); status != nil {
			statuses = append(statuses, status)
		}
	}
	if len(statuses) != 1 || !statuses[0].Running || statuses[0].Compactions.GetCount() != 0 || !slices.Contains(statuses[0].Changed, "running") || !slices.Contains(statuses[0].Changed, "compactions") {
		t.Fatalf("dispatch %v", statuses)
	}
}

func TestCompactedBeforeAcrossRestart(t *testing.T) {
	for _, result := range []string{"success", "failed"} {
		t.Run(result, func(t *testing.T) {
			f, g := newCompactFixture(t)
			f.must("session.compact", compactNow())
			f.started("compact")
			if result == "success" {
				g.release <- nil
			} else {
				g.release <- errors.New("failed")
			}
			f.waitIdle(sid)
			f.stop()
			f.restart()
			for _, text := range []string{"next", "later"} {
				f.must("session.send", send(text))
				f.started(text)
				want := result == "success" && text == "next"
				if got := listSessions(t, f.app, 1).Sessions[0].Compactions.GetCompactedBefore(); got != want {
					t.Fatalf("%s compactedBefore=%v", text, got)
				}
				g.release <- nil
				f.waitIdle(sid)
			}
		})
	}
}
