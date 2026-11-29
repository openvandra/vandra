package app

import (
	"context"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	sharedVoiceQuery  = "voice.shared"
	voiceChangedQuery = "voice.changed"
)

func readSharedVoice(b []byte, now time.Time) (voiceSetting, bool, error) {
	m := &apppb.SharedVoice{}
	if proto.Unmarshal(b, m) != nil {
		return voiceSetting{}, false, invalid("malformed voice setting")
	}
	c := voiceSetting{Kind: m.Kind, Volc: m.Volc, Ws: m.Ws, ChangedMs: m.ChangedMs, Removed: m.Removed}
	if c.Kind == 0 && c.Volc == nil && c.Ws == nil && c.ChangedMs == 0 && !c.Removed {
		return c, false, nil
	}
	if !c.valid() || !c.fits() || c.ChangedMs > now.Add(maxRelaySkew).UnixMilli() {
		return voiceSetting{}, false, invalid("malformed voice setting")
	}
	return c, true, nil
}

type voiceSharer struct{ a *App }

func (q voiceSharer) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share the voice setting"}
	}
	if proto.Unmarshal(args, &apppb.GetSharedVoice{}) != nil {
		return nil, invalid("malformed query")
	}
	if q.a.VoiceFile == "" {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node keeps no voice setting"}
	}
	q.a.voice.file.Lock()
	c := loadVoiceSetting(q.a.VoiceFile)
	q.a.voice.file.Unlock()
	return proto.Marshal(c.shared())
}

type voiceTold struct{ a *App }

func (q voiceTold) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share the voice setting"}
	}
	if proto.Unmarshal(args, &apppb.VoiceChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.voice.pull)
	return nil, nil
}

// voiceSyncLoop takes the other Nodes' setting at start, every few
// minutes and when one says it changed, and tells them when this Node's
// changes.
func (a *App) voiceSyncLoop(ctx context.Context) {
	if a.VoiceFile == "" || a.Nodes == nil {
		return
	}
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	a.pullAllVoice(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.pullAllVoice(ctx)
		case <-a.voice.pull:
			a.pullAllVoice(ctx)
		case <-a.voice.changed:
			a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
				_, _ = cl.Query(ctx, voiceChangedQuery, nil)
			})
		}
	}
}

func (a *App) pullAllVoice(ctx context.Context) {
	a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
		b, err := cl.Query(ctx, sharedVoiceQuery, nil)
		if err != nil {
			return
		}
		if theirs, ok, err := readSharedVoice(b, time.Now()); err == nil && ok {
			_ = a.takeVoice(ctx, theirs)
		}
	})
}
