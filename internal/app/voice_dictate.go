package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Bowl42/hark"
	"github.com/Bowl42/hark/api"
	"github.com/Bowl42/hark/engine/volc"
	"github.com/Bowl42/hark/engine/wsasr"
	"github.com/Bowl42/hark/session"
	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"golang.org/x/text/language"
	"google.golang.org/protobuf/proto"
)

const (
	maxVoiceChunk      = 64 << 10
	maxVoiceAudio      = 10 * 60 * hark.BytesPerSecond
	maxVoiceText       = 256 << 10
	maxVoiceSegments   = 16 << 10
	voiceFinishTimeout = 15 * time.Second
	voiceTakeTimeout   = 10*time.Minute + voiceFinishTimeout
)

var (
	voiceForbidden   = &state.Rejection{Code: "forbidden", Message: "only the Network's devices use dictation"}
	voiceUnavailable = &state.Rejection{Code: "unavailable", Message: "voice engine unavailable"}
)

func newVoiceEngine(c voiceSetting, url string) (hark.Engine, error) {
	switch c.Kind {
	case apppb.VoiceEngineKind_VOICE_ENGINE_KIND_VOLC:
		v := c.Volc
		return volc.New(volc.Config{APIKey: v.ApiKey, AppKey: v.AppKey, AccessKey: v.AccessKey, ResourceID: v.ResourceId, URL: url})
	case apppb.VoiceEngineKind_VOICE_ENGINE_KIND_WS:
		return wsasr.New(wsasr.Config{URL: url, Token: c.Ws.Token})
	}
	return nil, voiceUnavailable
}

func readStartDictation(payload []byte) (*apppb.StartDictation, error) {
	m := &apppb.StartDictation{}
	if proto.Unmarshal(payload, m) != nil || len(m.Language) > 128 {
		return nil, invalid("malformed dictation start")
	}
	if m.Language != "" {
		if _, err := language.Parse(m.Language); err != nil {
			return nil, invalid("invalid dictation language")
		}
	}
	return m, nil
}

// dictateVoice makes out a device's take: with the engine at the best
// address this Node reaches, or else on the reachable Node of the Network
// with the lowest latency.
func (a *App) dictateVoice(parent context.Context, peer keywire.Peer, payload []byte, ch state.Channel) error {
	if !device(peer) {
		return voiceForbidden
	}
	m, err := readStartDictation(payload)
	if err != nil {
		return err
	}
	held := a.heldVoice()
	if !held.live() {
		return voiceUnavailable
	}
	ctx, deadline := context.WithTimeout(parent, voiceTakeTimeout)
	defer deadline()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(context.Canceled)
	if s, ok := a.openVoiceSession(ctx, held, m); ok {
		return runDictation(ctx, cancel, parent, s, ch)
	}
	return a.forwardDictation(ctx, cancel, parent, held, payload, ch)
}

// serveForwardedDictation makes out a take another Node of the Network
// forwards; it never forwards it again.
func (a *App) serveForwardedDictation(parent context.Context, peer keywire.Peer, payload []byte, ch state.Channel) error {
	if !a.networkNode(peer) {
		return &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes forward dictation"}
	}
	m, err := readStartDictation(payload)
	if err != nil {
		return err
	}
	held := a.heldVoice()
	if !held.live() {
		return voiceUnavailable
	}
	ctx, deadline := context.WithTimeout(parent, voiceTakeTimeout)
	defer deadline()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(context.Canceled)
	s, ok := a.openVoiceSession(ctx, held, m)
	if !ok {
		return voiceUnavailable
	}
	return runDictation(ctx, cancel, parent, s, ch)
}

// openVoiceSession opens a take with the engine at each address worth
// trying in turn; a failed dial has the addresses probed again.
func (a *App) openVoiceSession(ctx context.Context, held voiceSetting, m *apppb.StartDictation) (*session.Session, bool) {
	build := a.voice.engine
	if build == nil {
		build = newVoiceEngine
	}
	options := map[string]any{}
	if m.Language != "" {
		options["language"] = m.Language
	}
	// Upstream errors may contain echoed credentials or URLs; keep its logs private too.
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, url := range a.voiceCandidates(held) {
		eng, err := build(held, url)
		if err != nil {
			continue
		}
		s, err := session.Open(ctx, eng, hark.Request{Options: options, Log: quiet}, session.Options{})
		if err == nil {
			return s, true
		}
		if ctx.Err() != nil {
			return nil, false
		}
		signal(a.voice.reprobe)
	}
	return nil, false
}

// runDictation relays a take between ch and the open session s, which it
// closes.
func runDictation(ctx context.Context, cancel context.CancelCauseFunc, parent context.Context, s *session.Session, ch state.Channel) error {
	defer func() { _ = s.Close() }()
	inputDone := make(chan struct{})
	defer func() { cancel(context.Canceled); <-inputDone }()
	go func() {
		defer close(inputDone)
		var finish sync.WaitGroup
		defer finish.Wait()
		total, finished := 0, false
		for {
			b, err := ch.Recv(ctx)
			if err != nil {
				cancel(voiceUnavailable)
				return
			}
			if finished || len(b)%2 != 0 || len(b) > maxVoiceChunk || len(b) > maxVoiceAudio-total {
				cancel(invalid("invalid dictation audio"))
				return
			}
			if len(b) == 0 {
				finished = true
				finish.Add(1)
				go func() {
					defer finish.Done()
					fctx, stop := context.WithTimeout(ctx, voiceFinishTimeout)
					defer stop()
					if s.Finish(fctx) != nil {
						cancel(voiceUnavailable)
					}
				}()
				continue
			}
			total += len(b)
			if s.Write(b) != nil {
				cancel(voiceUnavailable)
				return
			}
		}
	}()
	var doc api.Doc
	last := &apppb.Dictation{}
	for {
		u, err := s.Next(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return voiceDictationError(ctx, parent)
			}
			if errors.Is(err, io.EOF) {
				// Always acknowledge finalization, even if the words did not change.
				b, _ := proto.Marshal(last)
				return ch.Send(ctx, b)
			}
			return voiceUnavailable
		}
		if doc.Apply(u) != nil {
			return voiceUnavailable
		}
		if len(doc.Segments) > maxVoiceSegments {
			return invalid("dictation text too long")
		}
		var text, interim strings.Builder
		for i, seg := range doc.Segments {
			if i < doc.Commit {
				text.WriteString(seg.Text)
			} else {
				interim.WriteString(seg.Text)
			}
		}
		if text.Len()+interim.Len() > maxVoiceText {
			return invalid("dictation text too long")
		}
		next := &apppb.Dictation{Text: text.String(), Interim: interim.String()}
		if !proto.Equal(last, next) {
			b, _ := proto.Marshal(next)
			if err := ch.Send(ctx, b); err != nil {
				if ctx.Err() != nil {
					return voiceDictationError(ctx, parent)
				}
				return err
			}
			last = next
		}
	}
}

func voiceDictationError(ctx, parent context.Context) error {
	var rejection *state.Rejection
	if errors.As(context.Cause(ctx), &rejection) {
		return rejection
	}
	if parent.Err() != nil {
		return parent.Err()
	}
	return invalid("dictation take too long")
}
