package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

func TestCallerNativeTargetsAndExpiry(t *testing.T) {
	store := nativeStore{root: t.TempDir()}
	now := time.Now()
	record := func(target string, used time.Time) nativeRecord {
		return nativeRecord{Conversation: nativeName("synthetic-conversation"), Target: nativeName(target), Used: used, Native: &apppb.BridgeNative{Data: []byte(target), Mac: make([]byte, 32)}}
	}
	for i, target := range []string{"A", "B", "C"} {
		if err := store.save(record(target, now.Add(time.Duration(i)*time.Second))); err != nil {
			t.Fatal(err)
		}
	}
	if store.get(nativeName("synthetic-conversation"), nativeName("A")) != nil {
		t.Fatal("more than two targets retained")
	}
	for _, target := range []string{"B", "C"} {
		if s := store.get(nativeName("synthetic-conversation"), nativeName(target)); s == nil || string(s.Data) != target {
			t.Fatal("answering targets mixed")
		}
	}
	store.sweep(now.Add(nativeTTL + time.Minute))
	entries, err := os.ReadDir(store.root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expired blobs: %v %v", entries, err)
	}
}

func TestCallerNativeDeltasAreOpaqueAndBounded(t *testing.T) {
	a := &App{BridgesAddr: filepath.Join(t.TempDir(), "bridges.addr")}
	p := &apppb.Provider{ExitId: "synthetic-A", Engine: "claude"}
	turn := &apppb.BridgeTurn{Conversation: "synthetic-conversation"}
	forwarded := 0
	_, send := a.nativeBridge(p, "synthetic-session", turn, func(*apppb.BridgeEvent) error { forwarded++; return nil })
	delta := func(offset uint64, data string, final bool) {
		d := &apppb.BridgeNativeDelta{Offset: offset, Data: []byte(data)}
		if final {
			d.Binding = []byte("opaque binding")
			d.Mac = make([]byte, 32)
		}
		if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Native{Native: d}}); err != nil {
			t.Fatal(err)
		}
	}
	delta(0, "one", false)
	delta(3, "two", true)
	got, _ := a.nativeBridge(p, "synthetic-session", turn, func(*apppb.BridgeEvent) error { return nil })
	if string(got.GetNative().GetData()) != "onetwo" || forwarded != 0 {
		t.Fatal("opaque delta not assembled at caller")
	}
	delta(99, "wrong", true)
	got, _ = a.nativeBridge(p, "synthetic-session", turn, func(*apppb.BridgeEvent) error { return nil })
	if string(got.GetNative().GetData()) != "onetwo" {
		t.Fatal("out-of-order delta replaced checkpoint")
	}
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Native{Native: &apppb.BridgeNativeDelta{Data: make([]byte, maxNativeBlob+1), Mac: make([]byte, 32)}}}); err != nil {
		t.Fatal(err)
	}
	got, _ = a.nativeBridge(p, "synthetic-session", turn, func(*apppb.BridgeEvent) error { return nil })
	if string(got.GetNative().GetData()) != "onetwo" {
		t.Fatal("oversized delta replaced checkpoint")
	}
	other, _ := a.nativeBridge(&apppb.Provider{ExitId: "synthetic-B", Engine: "claude"}, "synthetic-session", turn, func(*apppb.BridgeEvent) error { return nil })
	if other.Native != nil {
		t.Fatal("another Exit received the blob")
	}
}

func TestCallerNativeCountBound(t *testing.T) {
	store := nativeStore{root: t.TempDir()}
	now := time.Now()
	for i := 0; i < maxNativeFiles+1; i++ {
		r := nativeRecord{Conversation: nativeName(fmt.Sprint("synthetic-conversation-", i)), Target: nativeName("A"), Used: now.Add(time.Duration(i) * time.Millisecond), Native: &apppb.BridgeNative{Data: []byte("synthetic"), Mac: make([]byte, 32)}}
		if err := store.save(r); err != nil {
			t.Fatal(err)
		}
	}
	files, err := os.ReadDir(store.root)
	if err != nil || len(files) != maxNativeFiles {
		t.Fatalf("files: %d %v", len(files), err)
	}
	if store.get(nativeName("synthetic-conversation-0"), nativeName("A")) != nil {
		t.Fatal("eviction was not LRU")
	}
}
