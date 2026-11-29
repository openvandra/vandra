package app

import (
	"context"
	"crypto/sha256"
	"net"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
)

const (
	voiceReachName   = "voice.reach"
	voiceReachQuery  = "voice.reach"
	volcDefaultURL   = "wss://openspeech.bytedance.com/api/v3/sauc/bigmodel_async"
	voiceProbeWait   = 3 * time.Second
	voiceProbeAtOnce = 4
	// voiceProbeGap is the least time between two probes; voiceNetCheck how
	// often the network's addresses are compared; voiceProbeEvery how often
	// the engine is probed while nothing changes.
	voiceProbeGap   = 10 * time.Second
	voiceNetCheck   = 30 * time.Second
	voiceProbeEvery = 10 * time.Minute
)

// voiceReach is how this Node last found the addresses in targets:
// reached holds each it reached, fastest first. A result holds only for
// the very addresses it probed, whatever the setting's time.
type voiceReach struct {
	changedMs int64
	probed    time.Time
	targets   []string
	reached   []string
	latency   []time.Duration
}

// of tells whether r is a probe of held's addresses.
func (r voiceReach) of(held voiceSetting) bool {
	return !r.probed.IsZero() && slices.Equal(r.targets, voiceTargets(held))
}

func (r voiceReach) row() *apppb.VoiceReach {
	if r.probed.IsZero() {
		return &apppb.VoiceReach{}
	}
	m := &apppb.VoiceReach{ProbedMs: r.probed.UnixMilli(), ChangedMs: r.changedMs}
	if len(r.reached) > 0 {
		m.Reachable, m.Url, m.LatencyMs = true, r.reached[0], int32(min(r.latency[0].Milliseconds(), 1<<31-1))
	}
	return m
}

// voiceTargets are the addresses to try for c, in its order.
func voiceTargets(c voiceSetting) []string {
	if urls := c.urls(); len(urls) > 0 {
		return urls
	}
	if c.Kind == apppb.VoiceEngineKind_VOICE_ENGINE_KIND_VOLC {
		return []string{volcDefaultURL}
	}
	return nil
}

// probeVoiceURL opens and closes a WebSocket to raw, sending nothing and
// no credential. An engine that answers at all, even refusing the unsigned
// handshake, is reached.
func probeVoiceURL(ctx context.Context, raw string) (time.Duration, bool) {
	ctx, cancel := context.WithTimeout(ctx, voiceProbeWait)
	defer cancel()
	start := time.Now()
	conn, resp, err := websocket.Dial(ctx, raw, nil)
	took := time.Since(start)
	if err == nil {
		_ = conn.CloseNow()
		return took, true
	}
	return took, resp != nil
}

// probeVoice probes every address of the held setting, a few at once,
// keeps what it found and publishes it.
func (a *App) probeVoice(ctx context.Context) {
	held := a.heldVoice()
	r := voiceReach{changedMs: held.ChangedMs, probed: time.Now()}
	if held.live() {
		probe := a.voice.probe
		if probe == nil {
			probe = probeVoiceURL
		}
		targets := voiceTargets(held)
		r.targets = targets
		took := make([]time.Duration, len(targets))
		ok := make([]bool, len(targets))
		slots := make(chan struct{}, voiceProbeAtOnce)
		var wg sync.WaitGroup
		for i, u := range targets {
			slots <- struct{}{}
			wg.Go(func() {
				defer func() { <-slots }()
				took[i], ok[i] = probe(ctx, u)
			})
		}
		wg.Wait()
		var order []int
		for i := range targets {
			if ok[i] {
				order = append(order, i)
			}
		}
		sort.SliceStable(order, func(x, y int) bool { return took[order[x]] < took[order[y]] })
		for _, i := range order {
			r.reached = append(r.reached, targets[i])
			r.latency = append(r.latency, took[i])
		}
	}
	if ctx.Err() != nil {
		return
	}
	a.voice.route.Lock()
	a.voice.reach = r
	a.voice.route.Unlock()
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		if !held.live() {
			return tx.Delete(voiceReachName, voiceReachName)
		}
		b, err := proto.Marshal(r.row())
		if err != nil {
			return err
		}
		return tx.Put(voiceReachName, voiceReachName, b)
	})
}

// voiceCandidates are the addresses to dial for held, fastest first:
// those the last probe reached, or all if it probed other addresses.
func (a *App) voiceCandidates(held voiceSetting) []string {
	a.voice.route.Lock()
	r := a.voice.reach
	a.voice.route.Unlock()
	if r.of(held) {
		return slices.Clone(r.reached)
	}
	return voiceTargets(held)
}

// netPrint sums this machine's network addresses, to tell when the
// network changed.
func netPrint() [32]byte {
	addrs, _ := net.InterfaceAddrs()
	s := make([]string, 0, len(addrs))
	for _, a := range addrs {
		s = append(s, a.String())
	}
	sort.Strings(s)
	h := sha256.New()
	for _, a := range s {
		h.Write([]byte(a + "\n"))
	}
	var out [32]byte
	h.Sum(out[:0])
	return out
}

// probedHeld tells whether the last probe was of the setting held.
func (a *App) probedHeld() bool {
	held := a.heldVoice()
	a.voice.route.Lock()
	defer a.voice.route.Unlock()
	return a.voice.reach.of(held)
}

// voiceRouteLoop probes the engine at start, when the setting changes, a
// dial fails or the network changes, and now and then; never twice within
// voiceProbeGap for the same setting.
func (a *App) voiceRouteLoop(ctx context.Context) {
	if a.VoiceFile == "" {
		return
	}
	check := time.NewTicker(voiceNetCheck)
	defer check.Stop()
	nets := netPrint()
	var last time.Time
	var later <-chan time.Time
	probe := func() {
		// A new setting is probed at once; it changes only as people do.
		if wait := voiceProbeGap - time.Since(last); wait > 0 && a.probedHeld() {
			if later == nil {
				later = time.After(wait)
			}
			return
		}
		later = nil
		last = time.Now()
		a.probeVoice(ctx)
	}
	probe()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.voice.reprobe:
			probe()
		case <-later:
			later = nil
			probe()
		case <-check.C:
			if n := netPrint(); n != nets || time.Since(last) >= voiceProbeEvery {
				nets = n
				probe()
			}
		}
	}
}

type voiceReachTeller struct{ a *App }

func (q voiceReachTeller) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes learn how a Node reaches the voice engine"}
	}
	if proto.Unmarshal(args, &apppb.GetVoiceReach{}) != nil {
		return nil, invalid("malformed query")
	}
	q.a.voice.route.Lock()
	r := q.a.voice.reach
	q.a.voice.route.Unlock()
	return proto.Marshal(r.row())
}
