package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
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
	if len(got.GetNative().GetData()) != 0 || got.GetNative().GetSize() != 6 || forwarded != 0 {
		t.Fatal("opaque delta not assembled at caller")
	}
	delta(99, "wrong", true)
	got, _ = a.nativeBridge(p, "synthetic-session", turn, func(*apppb.BridgeEvent) error { return nil })
	if got.GetNative().GetSize() != 6 {
		t.Fatal("out-of-order delta replaced checkpoint")
	}
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Native{Native: &apppb.BridgeNativeDelta{Data: make([]byte, maxNativeBlob+1), Mac: make([]byte, 32)}}}); err != nil {
		t.Fatal(err)
	}
	got, _ = a.nativeBridge(p, "synthetic-session", turn, func(*apppb.BridgeEvent) error { return nil })
	if got.GetNative().GetSize() != 6 {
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

// A session's subagents name its conversation too: each thread's
// checkpoint is its own, not overwritten by the one that ended last.
func TestCallerNativeKeepsAThreadEach(t *testing.T) {
	a := &App{BridgesAddr: filepath.Join(t.TempDir(), "bridges.addr")}
	p := &apppb.Provider{ExitId: "synthetic-A", Engine: "claude"}
	threads := []*apppb.BridgeTurn{
		{Conversation: "shared", System: "main", Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "main task"}}}},
		{Conversation: "shared", System: "subagent", Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "first subtask"}}}},
		{Conversation: "shared", System: "subagent", Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "second subtask"}}}},
	}
	for i, turn := range threads {
		_, send := a.nativeBridge(p, "synthetic-session", turn, func(*apppb.BridgeEvent) error { return nil })
		d := &apppb.BridgeNativeDelta{Data: []byte(fmt.Sprint("checkpoint ", i)), Binding: []byte("opaque"), Mac: make([]byte, 32)}
		if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Native{Native: d}}); err != nil {
			t.Fatal(err)
		}
	}
	for i, turn := range threads {
		// The thread's next turn: its opening unchanged.
		next := proto.CloneOf(turn)
		next.Items = append(next.Items, &apppb.BridgeItem{Kind: &apppb.BridgeItem_Assistant{Assistant: "ok"}}, &apppb.BridgeItem{Kind: &apppb.BridgeItem_User{User: "go on"}})
		conversation, target := nativeKeys(p, "synthetic-session", next)
		if got := a.nativeStore().get(conversation, target); got == nil || string(got.Data) != fmt.Sprint("checkpoint ", i) {
			t.Fatalf("thread %d checkpoint: %v", i, got)
		}
	}
}

// A session's threads are bounded as they are saved, the least recently
// used going first, without touching another session's.
func TestCallerNativeSessionBound(t *testing.T) {
	store := nativeStore{root: t.TempDir()}
	now := time.Now()
	thread := func(session string, i int) string {
		return nativeName(session) + "." + nativeName(fmt.Sprint(session, i))
	}
	save := func(session string, i int) {
		r := nativeRecord{Conversation: thread(session, i), Target: nativeName("A"), Used: now.Add(time.Duration(i) * time.Millisecond), Native: &apppb.BridgeNative{Data: []byte("synthetic"), Mac: make([]byte, 32)}}
		if err := store.save(r); err != nil {
			t.Fatal(err)
		}
	}
	save("other", 0)
	for i := range maxSessionNative + 1 {
		save("busy", i)
	}
	if store.get(thread("busy", 0), nativeName("A")) != nil || store.get(thread("busy", 1), nativeName("A")) == nil {
		t.Fatal("the session's least recently used thread was not the one dropped")
	}
	if store.get(thread("other", 0), nativeName("A")) == nil {
		t.Fatal("another session's checkpoint was dropped")
	}
}
