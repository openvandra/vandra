package app

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func followedTexts(v any) string {
	var out []string
	for _, t := range v.([]any) {
		m := t.(map[string]any)
		out = append(out, m["role"].(string)+":"+m["text"].(string))
	}
	return strings.Join(out, "|")
}

// A follow from now sees nothing of before; one that waits on the cursor
// is woken by what the session then writes, not by its time running out.
func TestFollowWaitsForWhatTheSessionWrites(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.send(sidB, "before")
	f.waitIdle(sidB)
	got := f.call(sidA, "session_follow", map[string]any{"session": f.app.sessionURI(sidB)})
	if followedTexts(got["turns"]) != "" || got["running"] != false || got["cursor"] == "" {
		t.Fatalf("first follow: %v", got)
	}
	args, _ := json.Marshal(map[string]any{"session": f.app.sessionURI(sidB), "cursor": got["cursor"], "wait": 60})
	start := time.Now()
	f.send(sidA, "call session_follow "+string(args))
	waiting := func() bool {
		f.app.followWaits.mu.Lock()
		defer f.app.followWaits.mu.Unlock()
		return f.app.followWaits.n > 0
	}
	for !waiting() && f.ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	f.send(sidB, "after")
	f.waitIdle(sidA)
	var next map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(f.said(sidA), "agent:")), &next); err != nil {
		t.Fatalf("follow said %q", f.said(sidA))
	}
	// Woken by the user's message or the reply's first live item,
	// whichever comes first.
	news := followedTexts(next["turns"]) + followedTexts(next["live"])
	if !strings.Contains(news, "after") && len(next["live"].([]any)) == 0 || time.Since(start) > 30*time.Second {
		t.Fatalf("waited %v for %v", time.Since(start), next)
	}
	f.waitIdle(sidB)
}

// A cursor of another conversation starts over from its beginning; a
// cursor that is not one, or the caller's own session, is refused.
func TestFollowRefusesAndStartsOver(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.send(sidB, "hello")
	f.waitIdle(sidB)
	got := f.call(sidA, "session_follow", map[string]any{"session": f.app.sessionURI(sidB), "cursor": "AQ.1.AA.0"})
	if got["started_over"] != true || !strings.HasPrefix(followedTexts(got["turns"]), "user:hello") {
		t.Fatalf("stale cursor: %v", got)
	}
	for _, tc := range []struct{ session, cursor, want string }{
		{f.app.sessionURI(sidA), "", "refused (self)"},
		{f.app.sessionURI(sidB), "bad", "error: invalid: "},
		{f.app.sessionURI("ccccccccccccccccccccccccca"), "", "refused (not_found)"},
	} {
		b, _ := json.Marshal(map[string]any{"session": tc.session, "cursor": tc.cursor})
		f.send(sidA, "call session_follow "+string(b))
		f.waitIdle(sidA)
		if said := f.said(sidA); !strings.Contains(said, tc.want) {
			t.Fatalf("follow %s %q: %s", tc.session, tc.cursor, said)
		}
	}
}

// Past the follows the Node lets wait at once, one more that would wait
// is refused rather than held.
func TestFollowsWaitingAreBounded(t *testing.T) {
	f, _ := newMessagingFixture(t)
	for range maxFollowWaiters {
		if _, _, ok := f.app.followWaits.watch(sidB); !ok {
			t.Fatal("refused below the bound")
		}
	}
	args, _ := proto.Marshal(&apppb.FollowSession{Id: sidB, WaitMs: 1000})
	_, err := f.app.followSession(f.ctx, keywire.Peer{}, args)
	var rej *state.Rejection
	if !errors.As(err, &rej) || rej.Code != "busy" {
		t.Fatalf("got %v", err)
	}
	f.app.followWaits.changed(sidB)
	if _, err := f.app.followSession(f.ctx, keywire.Peer{}, args); err != nil {
		t.Fatalf("after the waits ended: %v", err)
	}
}

func TestFollowOtherNode(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	two.send(sidB, "across")
	two.waitIdle(sidB)
	got := one.call(sidA, "session_follow", map[string]any{"session": two.app.sessionURI(sidB), "cursor": "AQ.1.AA.0"})
	if got["node"] != "two" || !strings.HasPrefix(followedTexts(got["turns"]), "user:across") {
		t.Fatalf("follow: %v", got)
	}
}
