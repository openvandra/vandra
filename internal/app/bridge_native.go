package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"path/filepath"
	"time"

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
	conversation := nativeName(session + "\x00" + turn.GetConversation())
	target := nativeName(p.GetExitId() + "\x00" + p.GetNode() + "\x00" + p.GetEngine() + "\x00" + p.GetEngineProvider())
	a.nativeMu.Lock()
	previous := a.nativeStore().get(conversation, target)
	a.nativeMu.Unlock()
	turn = proto.CloneOf(turn)
	turn.Native = previous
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
