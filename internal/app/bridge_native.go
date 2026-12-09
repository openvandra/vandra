package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func nativeName(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func (a *App) nativeStore() nativeStore {
	return nativeStore{root: filepath.Join(filepath.Dir(a.BridgesAddr), "bridge-native")}
}

func (a *App) nativeLoop(ctx context.Context) {
	sweep := func() { a.nativeMu.Lock(); defer a.nativeMu.Unlock(); a.nativeStore().sweep(time.Now()) }
	sweep()
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			sweep()
		}
	}
}

// nativeBridge holds opaque checkpoints at the caller, independently per target.
func (a *App) nativeBridge(p *apppb.Provider, session string, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) (*apppb.BridgeTurn, func(*apppb.BridgeEvent) error) {
	if a.BridgesAddr == "" {
		return turn, send
	}
	conversation, target := nativeKeys(p, session, turn)
	a.nativeMu.Lock()
	previous := a.nativeStore().get(conversation, target)
	a.nativeMu.Unlock()
	turn = proto.CloneOf(turn)
	turn.Native = nil
	if previous != nil {
		turn.Native = &apppb.BridgeNative{Size: uint64(len(previous.Data)), Binding: previous.Binding, Mac: previous.Mac}
	}
	var data []byte
	if previous != nil {
		data = append(data, previous.Data...)
	}
	valid := true
	return turn, func(event *apppb.BridgeEvent) error {
		d := event.GetNative()
		if d == nil {
			return send(event)
		}
		if d.Offset == 0 {
			data = nil
			valid = true
		}
		if !valid || d.Offset != uint64(len(data)) || len(d.Data) > maxNativeBlob-len(data) || len(d.Binding) > 1<<20 {
			valid = false
			return nil
		}
		data = append(data, d.Data...)
		if len(d.Mac) == 0 {
			return nil
		}
		if len(d.Mac) != 32 {
			valid = false
			return nil
		}
		record := nativeRecord{Conversation: conversation, Target: target, Used: time.Now(), Native: &apppb.BridgeNative{Data: data, Binding: d.Binding, Mac: d.Mac}}
		a.nativeMu.Lock()
		err := a.nativeStore().save(record)
		a.nativeMu.Unlock()
		if err != nil {
			slog.Warn("bridge native checkpoint not saved", "error", err)
		}
		return nil
	}
}

// nativeKeys key a checkpoint by its session's conversation thread, as
// Claude Code's subagents and side requests share its conversation's name
// but each answer on a thread of its own, and by the Exit answering. The
// thread's key begins with its session's, which the store bounds.
func nativeKeys(p *apppb.Provider, session string, turn *apppb.BridgeTurn) (string, string) {
	return nativeName(session) + "." + nativeName(session+"\x00"+turn.GetConversation()+"\x00"+bridgeconv.Thread(turn)), nativeName(p.GetExitId() + "\x00" + p.GetNode() + "\x00" + p.GetEngine() + "\x00" + p.GetEngineProvider())
}

// answerNative performs at most one checkpoint resend, before any answer.
func (a *App) answerNative(p *apppb.Provider, session string, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error, answer func(*apppb.BridgeTurn, func(*apppb.BridgeEvent) error) error) error {
	turn, send = a.nativeBridge(p, session, turn, send)
	requested, started := false, false
	err := answer(turn, func(e *apppb.BridgeEvent) error {
		if e.GetNativeNeeded() != nil {
			if requested || started || turn.Native == nil {
				return errors.New("engine requested an unexpected native checkpoint")
			}
			requested = true
			return nil
		}
		if requested {
			return errors.New("engine answered after requesting a native checkpoint")
		}
		started = true
		return send(e)
	})
	if err != nil || !requested {
		return err
	}
	retry := proto.CloneOf(turn)
	retry.Native = nil
	conversation, target := nativeKeys(p, session, turn)
	a.nativeMu.Lock()
	checkpoint := a.nativeStore().get(conversation, target)
	a.nativeMu.Unlock()
	reference := turn.Native
	if checkpoint != nil && uint64(len(checkpoint.Data)) == reference.Size && bytes.Equal(checkpoint.Binding, reference.Binding) && bytes.Equal(checkpoint.Mac, reference.Mac) {
		retry.Native = checkpoint
	}
	return answer(retry, func(e *apppb.BridgeEvent) error {
		if e.GetNativeNeeded() != nil {
			return errors.New("engine requested a native checkpoint more than once")
		}
		return send(e)
	})
}
