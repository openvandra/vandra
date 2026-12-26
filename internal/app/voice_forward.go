package app

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	voiceDictateChannel = "voice.dictate"
	// voiceForwardWait bounds asking the other Nodes how they reach the
	// engine, and then opening the take on the one chosen.
	voiceForwardWait = 5 * time.Second
)

// voiceForwarder is the other Node that reaches the engine of held with
// the lowest latency.
func (a *App) voiceForwarder(ctx context.Context, held voiceSetting) (keywire.NodeID, bool) {
	if a.Nodes == nil {
		return keywire.NodeID{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, voiceForwardWait)
	defer cancel()
	var mu sync.Mutex
	var best keywire.NodeID
	bestMs := int32(-1)
	var wg sync.WaitGroup
	for _, n := range a.Nodes.Others() {
		wg.Go(func() {
			cl, err := a.Nodes.Client(ctx, n.ID)
			if err != nil {
				return
			}
			b, err := cl.Query(ctx, voiceReachQuery, nil)
			r := &apppb.VoiceReach{}
			if err != nil || proto.Unmarshal(b, r) != nil || !r.Reachable || r.LatencyMs < 0 ||
				r.ChangedMs != held.ChangedMs || !held.hasURL(r.Url) {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if bestMs < 0 || r.LatencyMs < bestMs {
				best, bestMs = n.ID, r.LatencyMs
			}
		})
	}
	wg.Wait()
	return best, bestMs >= 0
}

// forwardDictation has another Node of the Network make out the take on
// ch, relaying it both ways until either side ends it.
func (a *App) forwardDictation(ctx context.Context, cancel context.CancelCauseFunc, parent context.Context, held voiceSetting, payload []byte, ch state.Channel) error {
	node, ok := a.voiceForwarder(ctx, held)
	if !ok {
		return voiceUnavailable
	}
	opening := time.AfterFunc(voiceForwardWait, func() { cancel(voiceUnavailable) })
	cl, err := a.Nodes.Client(ctx, node)
	if err != nil {
		opening.Stop()
		return voiceUnavailable
	}
	far, err := cl.OpenChannel(ctx, voiceDictateChannel, payload)
	if !opening.Stop() || err != nil {
		if err == nil {
			_ = far.Close()
		}
		return voiceForwardError(ctx, parent, err)
	}
	defer func() { _ = far.Close() }()
	inputDone := make(chan struct{})
	defer func() { cancel(context.Canceled); <-inputDone }()
	go func() {
		defer close(inputDone)
		for {
			b, err := ch.Recv(ctx)
			if err != nil {
				cancel(voiceUnavailable)
				return
			}
			if err := far.Send(ctx, b); err != nil {
				cancel(voiceUnavailable)
				return
			}
		}
	}()
	for {
		b, err := far.Recv(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return voiceForwardError(ctx, parent, err)
		}
		if err := ch.Send(ctx, b); err != nil {
			if ctx.Err() != nil {
				return voiceDictationError(ctx, parent)
			}
			return err
		}
	}
}

// voiceForwardError tells the device what the serving Node refused, as
// it would have itself: the refusals it passes are its own, never the
// engine's words.
func voiceForwardError(ctx, parent context.Context, err error) error {
	if ctx.Err() != nil {
		return voiceDictationError(ctx, parent)
	}
	var f *state.Failure
	if errors.As(err, &f) && f.Code == "invalid" {
		return invalid(f.Message)
	}
	return voiceUnavailable
}
