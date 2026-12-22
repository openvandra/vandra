package codex

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
)

// A turn that runs on past an error leaves its thread at systemError, not
// active: it is still ended before the next prompt, which would otherwise
// be added to it.
func TestATurnRunningPastAnErrorIsEndedBeforeTheNext(t *testing.T) {
	for name, masked := range map[string]bool{"listed in progress": false, "listed interrupted": true} {
		t.Run(name, func(t *testing.T) {
			a, s := newServer(t)
			errc, r := startHanging(t, a, "hang")
			a.Close()
			if err := <-errc; err == nil {
				t.Fatal("turn survived its connection")
			}
			s.mu.Lock()
			s.errored, s.masked = true, masked
			s.mu.Unlock()
			bound := session
			bound.Native = r.bound[0]
			from := len(methodsAfter(s, 0))
			next := &recorder{}
			if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, next); err != nil {
				t.Fatal(err)
			}
			got := methodsAfter(s, from)
			ended, started := slices.Index(got, "turn/interrupt"), slices.Index(got, "turn/start")
			if ended < 0 || started < ended || !slices.Contains(next.live, "m-turn-2=agent:Hello") {
				t.Fatalf("methods %v, live %q", got, next.live)
			}
		})
	}
}

// A turn that may be running on, but cannot be recorded as such, holds up
// the next: the thread is not taken to be at rest.
func TestATurnThatCannotBeRecordedHoldsUpTheNext(t *testing.T) {
	for held, provider := range map[string]string{"its provider": "", "another of Vandra's": "vandra-gone"} {
		for _, why := range []string{"list outdated", "no room", "another known"} {
			t.Run(why+", "+held, func(t *testing.T) {
				a, s := newServer(t)
				s.held, s.errored, s.masked, s.active = provider, true, true, "turn-old"
				// The session's own, which it would end were it recorded.
				s.clients = map[string]any{"turn-old": "s/1"}
				if why == "list outdated" {
					s.onList = func() {
						s.notifyThread("thr-old", "thread/status/changed", map[string]any{"status": map[string]any{"type": "systemError"}})
					}
				}
				r, err := a.connect(ctx(t))
				if err != nil {
					t.Fatal(err)
				}
				r.mu.Lock()
				switch why {
				case "no room":
					for i := range maxActive {
						r.active[fmt.Sprint("other-", i)] = "turn"
					}
				case "another known":
					r.active["thr-old"] = "turn-new"
				}
				r.mu.Unlock()
				bound := session
				bound.Native = "thr-old"
				err = a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
				sent := methodsAfter(s, 0)
				if !errors.Is(err, errUnnamed) || slices.Contains(sent, "turn/start") || slices.Contains(sent, "thread/start") {
					t.Fatalf("ended %v, sent %v", err, sent)
				}
			})
		}
	}
}

// One interrupted as its thread's turns are listed stays listed so: having
// been told to have ended, it is not running on.
func TestATurnEndingAsItIsListedAtAnErrorIsOver(t *testing.T) {
	a, s := newServer(t)
	s.errored, s.masked, s.active = true, true, "turn-old"
	var once sync.Once
	s.onList = func() {
		once.Do(func() {
			s.done("turn-old", "interrupted", "")
		})
	}
	bound := session
	bound.Native = "thr-old"
	next := &recorder{}
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, next); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(next.live, "m-turn-1=agent:Hello") || len(s.interrupts) != 0 {
		t.Fatalf("live %q, interrupts %v", next.live, s.interrupts)
	}
}
