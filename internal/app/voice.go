package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Bowl42/hark"
	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const voiceName = "voice"

type voiceRun struct {
	file          sync.Mutex
	changed, pull chan struct{}
	// reprobe asks the route loop to probe the engine's addresses again.
	reprobe chan struct{}
	route   sync.Mutex
	reach   voiceReach
	// engine and probe replace the real ones in tests.
	engine func(c voiceSetting, url string) (hark.Engine, error)
	probe  func(ctx context.Context, url string) (time.Duration, bool)
}

func (a *App) heldVoice() voiceSetting {
	a.voice.file.Lock()
	defer a.voice.file.Unlock()
	return loadVoiceSetting(a.VoiceFile)
}

func putVoice(tx state.Tx, c voiceSetting) error {
	if !c.live() {
		return tx.Delete(voiceName, voiceName)
	}
	b, err := proto.Marshal(c.row())
	if err != nil {
		return err
	}
	return tx.Put(voiceName, voiceName, b)
}

func (a *App) saveVoice(tx state.Tx, peer keywire.Peer, m *apppb.SaveVoice) error {
	if !device(peer) {
		return voiceForbidden
	}
	if a.VoiceFile == "" {
		return voiceUnavailable
	}
	a.voice.file.Lock()
	defer a.voice.file.Unlock()
	held := loadVoiceSetting(a.VoiceFile)
	next, err := mergeVoice(m, held)
	if err != nil {
		return err
	}
	return a.changeVoice(tx, next, held)
}

func (a *App) removeVoice(tx state.Tx, peer keywire.Peer, _ *apppb.RemoveVoice) error {
	if !device(peer) {
		return voiceForbidden
	}
	if a.VoiceFile == "" {
		return voiceUnavailable
	}
	a.voice.file.Lock()
	defer a.voice.file.Unlock()
	return a.changeVoice(tx, voiceSetting{Removed: true}, loadVoiceSetting(a.VoiceFile))
}

// The caller holds the file lock; commands already hold the store transaction.
func (a *App) changeVoice(tx state.Tx, next, held voiceSetting) error {
	next.ChangedMs = max(time.Now().UnixMilli(), held.ChangedMs+1)
	if err := saveVoiceSetting(a.VoiceFile, next); errors.Is(err, errVoiceTooLarge) {
		return invalid("the addresses are too long together to keep")
	} else if err != nil {
		return voiceUnavailable
	}
	signal(a.voice.changed)
	signal(a.voice.reprobe)
	return putVoice(tx, next)
}

func (a *App) publishVoice(ctx context.Context) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		a.voice.file.Lock()
		defer a.voice.file.Unlock()
		return putVoice(tx, loadVoiceSetting(a.VoiceFile))
	})
}

func (a *App) takeVoice(ctx context.Context, next voiceSetting) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		a.voice.file.Lock()
		defer a.voice.file.Unlock()
		if !voiceNewer(next, loadVoiceSetting(a.VoiceFile)) {
			return nil
		}
		if err := saveVoiceSetting(a.VoiceFile, next); err != nil {
			return voiceUnavailable
		}
		signal(a.voice.changed)
		signal(a.voice.reprobe)
		return putVoice(tx, next)
	})
}
