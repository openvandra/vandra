package app

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/hark"
	"github.com/Bowl42/hark/engine/mock"
	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// voiceNodes are two Nodes of a Network sharing one engine that only the
// second reaches; second makes the second's engine for each take.
func voiceNodes(t *testing.T, second func() (hark.Engine, error)) (one, two *fixture, oneNodes *testNodes, oneDialed *atomic.Int32) {
	t.Helper()
	oneDialed = &atomic.Int32{}
	n := 0
	one, two, oneNodes, _ = newNodeFixtures(t, func(a *App) {
		a.VoiceFile = filepath.Join(t.TempDir(), "voice.json")
		reaches := n == 1
		n++
		a.voice.probe = func(context.Context, string) (time.Duration, bool) { return time.Millisecond, reaches }
		a.voice.engine = func(voiceSetting, string) (hark.Engine, error) {
			if reaches {
				return second()
			}
			oneDialed.Add(1)
			return failingVoiceEngine{}, nil
		}
	})
	mustVoice(t, two, "voice.save", voiceWS(voiceTestSecret))
	for _, f := range []*fixture{one, two} {
		f.eventually("the engine probed", func() bool { return f.app.heldVoice().live() && f.app.probedHeld() })
	}
	return one, two, oneNodes, oneDialed
}

func TestVoiceForwardsATakeToTheNodeThatReachesTheEngine(t *testing.T) {
	var takes atomic.Int32
	eng, _ := mock.New(mock.Config{})
	closed := make(chan struct{})
	one, _, _, oneDialed := voiceNodes(t, func() (hark.Engine, error) {
		if takes.Add(1) == 1 {
			return mock.New(mock.Config{StepMS: 1})
		}
		return waitingVoiceEngine{Engine: eng, opened: make(chan struct{}), closed: closed}, nil
	})
	row := &apppb.VoiceReach{}
	if proto.Unmarshal(one.rows(voiceReachName)[voiceReachName], row) != nil || row.Reachable {
		t.Fatal("the Node that does not reach the engine says it does")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ch := newPipeChannel()
	ch.toServer <- make([]byte, 32)
	ch.toServer <- nil
	if err := one.app.dictateVoice(ctx, member, nil, ch); err != nil {
		t.Fatal(err)
	}
	var last *apppb.Dictation
	for len(ch.toClient) > 0 {
		last = readDictation(t, ctx, ch)
	}
	if last.GetText() != "今天" || oneDialed.Load() != 0 {
		t.Fatalf("forwarded take gave %v, direct dials %d", last, oneDialed.Load())
	}

	// A device that drops the take has the serving Node drop it too.
	ch = newPipeChannel()
	ch.toServer <- make([]byte, 32)
	done := make(chan error, 1)
	go func() { done <- one.app.dictateVoice(ctx, member, nil, ch) }()
	for takes.Load() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	close(ch.toServer)
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("the serving Node kept the dropped take")
	}
	if err := <-done; err == nil {
		t.Fatal("dropped take succeeded")
	}
}

func TestVoiceOnlyTheNetworksNodesForwardAndNeverTwice(t *testing.T) {
	one, two, oneNodes, oneDialed := voiceNodes(t, func() (hark.Engine, error) { return mock.New(mock.Config{StepMS: 1}) })
	for name, peer := range outsiders() {
		if peer.Role != keywire.RoleMember {
			if err := asKeywire(two.app, peer, state.KindOpenChannel, voiceDictateChannel, func() error { return two.app.dictateVoice(two.ctx, peer, nil, newPipeChannel()) }); err == nil {
				t.Errorf("%s used dictation", name)
			} else {
				refusedAs(t, "forbidden", err)
			}
		}
		if err := asKeywire(two.app, peer, state.KindQuery, voiceReachQuery, func() error { _, err := (voiceReachTeller{two.app}).Query(two.ctx, peer, nil); return err }); err == nil {
			t.Errorf("%s learnt how a Node reaches the engine", name)
		}
	}
	// One, which does not reach the engine, is forwarded a take: it does
	// not pass it back to two, which does.
	fromTwo := keywire.Peer{Role: keywire.RoleOwner, Node: oneNodes.other.ID}
	refusedAs(t, "unavailable", one.app.dictateVoice(one.ctx, fromTwo, nil, newPipeChannel()))
	if oneDialed.Load() != 0 {
		t.Fatal("a Node that does not reach the engine dialed it")
	}
}
