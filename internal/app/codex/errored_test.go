package codex

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/openvandra/vandra/internal/app"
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

// A turn that ended leaves its thread at systemError until the next starts,
// which it does not hold up.
func TestAThreadLeftAtAnErrorTakesTheNextTurn(t *testing.T) {
	for _, status := range []string{"failed", "completed", "interrupted"} {
		t.Run(status, func(t *testing.T) {
			a, s, ref := endedAtError(t, status)
			next := &recorder{}
			if err := nextNode(t, a).Turn(ctx(t), ref, app.Prompt{Text: "hi"}, next); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(next.live, "m-turn-2=agent:Hello") {
				t.Fatalf("live %q", next.live)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			// One listed as interrupted may be running on.
			if asked := len(s.interrupts) > 0; asked != (status == "interrupted") {
				t.Fatalf("interrupts %v", s.interrupts)
			}
		})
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

// Only a turn the thread's error can be of, or one still running, is
// followed again at systemError.
func TestAtAnErrorOnlyTheTurnThatFailedIsFollowedAgain(t *testing.T) {
	for _, status := range []string{"failed", "completed", "interrupted"} {
		t.Run(status, func(t *testing.T) {
			a, _, ref := endedAtError(t, status)
			f := &receipting{recorder: &recorder{}}
			err := nextNode(t, a).Reattach(ctx(t), ref, f)
			got, _ := f.given()
			if status == "failed" {
				if err == nil || !strings.Contains(err.Error(), "model unavailable") || !slices.Equal(got, []string{ref.Receipt}) {
					t.Fatalf("ended %v with %v", err, got)
				}
				return
			}
			if !errors.Is(err, app.ErrReceiptMismatch) || len(got) != 0 || len(f.accounts) != 0 {
				t.Fatalf("ended %v, told %v %v", err, got, f.accounts)
			}
		})
	}
	t.Run("another running", func(t *testing.T) {
		a, s, ref := endedAtError(t, "completed")
		s.mu.Lock()
		s.active, s.listed = "turn-2", map[string]any{"id": "turn-1", "status": "completed"}
		s.mu.Unlock()
		f := &receipting{recorder: &recorder{}}
		err := nextNode(t, a).Reattach(ctx(t), ref, f)
		if got, _ := f.given(); !errors.Is(err, app.ErrReceiptMismatch) || len(got) != 0 {
			t.Fatalf("ended %v with %v", err, got)
		}
	})
}

// The list a turn is confirmed by is held to the same as the one its thread
// was resumed with, and to the turn that one gave.
func TestAtAnErrorTheTurnIsConfirmedByWhatWasFound(t *testing.T) {
	for name, tc := range map[string]struct {
		first  map[string]any
		status string
	}{
		"none, then completed":      {status: "completed"},
		"another failed, then this": {first: map[string]any{"id": "turn-2", "status": "failed"}, status: "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			a, s, ref := endedAtError(t, tc.status)
			s.mu.Lock()
			s.last, s.listed = tc.first, s.last
			s.mu.Unlock()
			f := &receipting{recorder: &recorder{}}
			err := nextNode(t, a).Reattach(ctx(t), ref, f)
			if got, _ := f.given(); !errors.Is(err, app.ErrReceiptMismatch) || len(got) != 0 || len(f.accounts) != 0 {
				t.Fatalf("ended %v, told %v %v", err, got, f.accounts)
			}
		})
	}
}

// A turn that fails as its thread, just resumed active, is asked for it is
// told as it failed, not given up on.
func TestATurnFailingAsItIsFollowedAgainIsToldSo(t *testing.T) {
	a, s, ref := endedAtError(t, "failed")
	s.mu.Lock()
	s.errored, s.wasActive = false, true
	s.read = map[string]any{"id": ref.Native, "status": map[string]any{"type": "systemError"}}
	s.onList = sync.OnceFunc(func() {
		s.notify("turn/completed", map[string]any{"turn": map[string]any{"id": "turn-1", "status": "failed"}})
	})
	s.mu.Unlock()
	f := &receipting{recorder: &recorder{}}
	err := nextNode(t, a).Reattach(ctx(t), ref, f)
	if got, _ := f.given(); err == nil || !strings.Contains(err.Error(), "model unavailable") || !slices.Equal(got, []string{ref.Receipt}) {
		t.Fatalf("ended %v with %v", err, got)
	}
}

// endedAtError runs a turn that ends with status, its thread left at
// systemError and its Node stopped, and returns the turn to follow again.
func endedAtError(t *testing.T, status string) (*Agent, *server, app.SessionRef) {
	t.Helper()
	a, s := newServer(t)
	ref := session
	ref.Turn = "s/1"
	r := &receipting{recorder: &recorder{}}
	if err := a.Turn(ctx(t), ref, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	a.Close()
	acked, _ := r.given()
	ref.Native, ref.Receipt = r.bound[0], acked[0]
	s.mu.Lock()
	s.errored = true
	s.last = map[string]any{"id": "turn-1", "status": status}
	if status == "failed" {
		s.last["error"] = map[string]any{"message": "model unavailable"}
	}
	s.mu.Unlock()
	return a, s, ref
}
