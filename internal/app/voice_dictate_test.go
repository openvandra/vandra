package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/hark"
	"github.com/Bowl42/hark/engine/mock"
	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func dictationApp(t *testing.T) *App {
	t.Helper()
	a := &App{VoiceFile: filepath.Join(t.TempDir(), "voice.json")}
	c, err := mergeVoice(voiceWS(voiceTestSecret), voiceSetting{})
	if err != nil {
		t.Fatal(err)
	}
	if err := saveVoiceSetting(a.VoiceFile, c); err != nil {
		t.Fatal(err)
	}
	a.voice.engine = func(voiceSetting, string) (hark.Engine, error) { return mock.New(mock.Config{StepMS: 1}) }
	return a
}

func readDictation(t *testing.T, ctx context.Context, ch *pipeChannel) *apppb.Dictation {
	t.Helper()
	select {
	case b := <-ch.toClient:
		var m apppb.Dictation
		if err := proto.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return &m
	case <-ctx.Done():
		t.Fatal("no dictation update")
		return nil
	}
}

func TestVoiceEmptyMessageFinalizesWordsAndEndsCleanly(t *testing.T) {
	a := dictationApp(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ch := newPipeChannel()
	done := make(chan error, 1)
	go func() { done <- a.dictateVoice(ctx, member, nil, ch) }()
	ch.toServer <- make([]byte, 32)
	interim := readDictation(t, ctx, ch)
	if interim.Text != "" || interim.Interim != "今天" {
		t.Fatal("unexpected interim", interim)
	}
	ch.toServer <- nil
	final := readDictation(t, ctx, ch)
	if final.Text != "今天" || final.Interim != "" {
		t.Fatal("final words missing", final)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("take did not end")
	}
}

type waitingVoiceEngine struct {
	hark.Engine
	opened, closed chan struct{}
}

func (e waitingVoiceEngine) Open(ctx context.Context, r hark.Request, out hark.Output) (hark.Stream, error) {
	s, err := e.Engine.Open(ctx, r, out)
	close(e.opened)
	return &waitingVoiceStream{Stream: s, closed: e.closed}, err
}

type waitingVoiceStream struct {
	hark.Stream
	closed chan struct{}
}

func (s *waitingVoiceStream) Finish(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
func (s *waitingVoiceStream) Close() error                     { close(s.closed); return s.Stream.Close() }

func TestVoiceRejectsInvalidAudioAndAbortsDroppedTakes(t *testing.T) {
	for name, msgs := range map[string][][]byte{
		"odd": {{1}}, "oversized": {make([]byte, maxVoiceChunk+2)}, "after finish": {nil, {0, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			a := dictationApp(t)
			eng, _ := mock.New(mock.Config{})
			closed := make(chan struct{})
			a.voice.engine = func(voiceSetting, string) (hark.Engine, error) {
				return waitingVoiceEngine{Engine: eng, opened: make(chan struct{}), closed: closed}, nil
			}
			ch := newPipeChannel()
			for _, m := range msgs {
				ch.toServer <- m
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			refusedAs(t, "invalid", a.dictateVoice(ctx, member, nil, ch))
			select {
			case <-closed:
			case <-ctx.Done():
				t.Fatal("engine not closed")
			}
		})
	}
	t.Run("dropped", func(t *testing.T) {
		a := dictationApp(t)
		ch := newPipeChannel()
		close(ch.toServer)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := a.dictateVoice(ctx, member, nil, ch); err == nil {
			t.Fatal("dropped take succeeded")
		}
		if len(ch.toClient) != 0 {
			t.Fatal("dropped take finalized")
		}
	})
}

func TestVoiceRefusalsDoNotExposeEngineErrors(t *testing.T) {
	a := dictationApp(t)
	refusedAs(t, "forbidden", a.dictateVoice(context.Background(), keywire.Peer{Role: keywire.RoleGuest}, nil, newPipeChannel()))
	empty := &App{}
	refusedAs(t, "unavailable", empty.dictateVoice(context.Background(), member, nil, newPipeChannel()))
	a.voice.engine = func(voiceSetting, string) (hark.Engine, error) { return nil, errors.New(voiceTestSecret) }
	err := a.dictateVoice(context.Background(), member, nil, newPipeChannel())
	refusedAs(t, "unavailable", err)
	if strings.Contains(err.Error(), voiceTestSecret) {
		t.Fatal("secret exposed")
	}
}

func TestVoiceTakeLimitAndCancellationReleaseTheEngine(t *testing.T) {
	for _, drop := range []bool{false, true} {
		name := "audio limit"
		if drop {
			name = "cancel"
		}
		t.Run(name, func(t *testing.T) {
			a := dictationApp(t)
			eng, _ := mock.New(mock.Config{})
			opened, closed := make(chan struct{}), make(chan struct{})
			a.voice.engine = func(voiceSetting, string) (hark.Engine, error) {
				if drop {
					return waitingVoiceEngine{Engine: eng, opened: opened, closed: closed}, nil
				}
				return eng, nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			ch := newPipeChannel()
			done := make(chan error, 1)
			go func() { done <- a.dictateVoice(ctx, member, nil, ch) }()
			if drop {
				<-opened
				cancel()
			} else {
				// Reuse one bounded chunk; the limit applies across messages.
				chunk := make([]byte, maxVoiceChunk)
				for n := 0; n <= maxVoiceAudio; n += len(chunk) {
					select {
					case ch.toServer <- chunk:
					case <-ctx.Done():
						t.Fatal("audio limit did not stop input")
					}
				}
			}
			select {
			case err := <-done:
				if drop {
					if !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
				} else {
					refusedAs(t, "invalid", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("dictation did not stop")
			}
			if !drop {
				return
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("engine was not closed")
			}
		})
	}
}

type failingVoiceEngine struct{}

func (failingVoiceEngine) Open(context.Context, hark.Request, hark.Output) (hark.Stream, error) {
	return nil, errors.New(voiceTestSecret)
}

func TestVoiceDialErrorsNeverReachTheDevice(t *testing.T) {
	a := dictationApp(t)
	a.voice.engine = func(voiceSetting, string) (hark.Engine, error) { return failingVoiceEngine{}, nil }
	err := a.dictateVoice(context.Background(), member, nil, newPipeChannel())
	refusedAs(t, "unavailable", err)
	if strings.Contains(err.Error(), voiceTestSecret) {
		t.Fatal("engine error leaked a secret")
	}
}

type excessiveVoiceEngine struct{ segments []hark.Segment }

func (e excessiveVoiceEngine) Open(ctx context.Context, r hark.Request, out hark.Output) (hark.Stream, error) {
	eng, _ := mock.New(mock.Config{})
	s, err := eng.Open(ctx, r, out)
	out.Update(e.segments)
	return s, err
}

func TestVoiceBoundsTheRecognitionDocument(t *testing.T) {
	for name, segments := range map[string][]hark.Segment{
		"text":     {{Text: strings.Repeat("a", maxVoiceText+1)}},
		"segments": make([]hark.Segment, maxVoiceSegments+1),
	} {
		t.Run(name, func(t *testing.T) {
			if name == "segments" {
				for i := range segments {
					segments[i].Text = "a"
				}
			}
			a := dictationApp(t)
			a.voice.engine = func(voiceSetting, string) (hark.Engine, error) { return excessiveVoiceEngine{segments: segments}, nil }
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			refusedAs(t, "invalid", a.dictateVoice(ctx, member, nil, newPipeChannel()))
		})
	}
}
