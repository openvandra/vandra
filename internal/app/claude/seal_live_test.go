package claude

import (
	"bytes"
	"crypto/sha256"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// A run whose ID goes live while openSealed reads with the lock let go is
// not given the snapshot: the live run owns the ID.
func TestOpenSealedLosesIDGoneLive(t *testing.T) {
	for name, goLive := range map[string]func(a *Agent, id string){
		"engine session": func(a *Agent, id string) { a.engineSessions = map[string]bool{id: true} },
		"fork":           func(a *Agent, id string) { a.keptRefs = map[string]int{id: 1} },
		"kept":           func(a *Agent, id string) { a.kept = map[string]*keptRun{id: {ID: id}} },
		"uncertain":      func(a *Agent, id string) { a.unknownSeals = map[string]bool{id: true} },
	} {
		t.Run(name, func(t *testing.T) {
			a := &Agent{Vault: t.TempDir()}
			k := keptRun{ID: newID(), Group: "group", GrantID: "grant"}
			data := []byte("synthetic record")
			k.digest = sha256.Sum256(data)
			binding := []byte("binding")
			key := bytes.Repeat([]byte{7}, 32)
			if err := a.publish(t.Context(), snapshot(&k, binding, uint64(len(data))), key, data); err != nil {
				t.Fatal(err)
			}
			// Hold the ID so openSealed waits with mu let go.
			a.mu.Lock()
			release := a.holdID(k.ID)
			a.mu.Unlock()
			got := make(chan *keptRun, 1)
			go func() {
				turn := &apppb.BridgeTurn{SealKey: bytes.Clone(key), Native: &apppb.BridgeNative{Binding: binding, Size: uint64(len(data))}}
				a.mu.Lock()
				defer a.mu.Unlock()
				got <- a.openSealed(&k, turn)
			}()
			for waiting := false; !waiting; {
				a.mu.Lock()
				waiting = a.idLocks[k.ID].users == 2
				a.mu.Unlock()
				time.Sleep(time.Millisecond)
			}
			a.mu.Lock()
			goLive(a, k.ID)
			release()
			a.mu.Unlock()
			if r := <-got; r != nil || k.data != nil || k.origin == "sealed" {
				t.Fatal("snapshot given to a run whose ID went live")
			}
			if len(a.idLocks) != 0 {
				t.Fatal("ID hold left")
			}
		})
	}
}

// The sweep leaves an uncertain ID's file: it may be the only copy of a
// snapshot whose directory sync failed.
func TestSweepSealsKeepsUncertain(t *testing.T) {
	a := &Agent{Vault: t.TempDir()}
	key := bytes.Repeat([]byte{6}, 32)
	data := []byte("synthetic record")
	uncertain, other := newID(), newID()
	for _, id := range []string{uncertain, other} {
		k := &keptRun{ID: id, Group: "group", GrantID: "grant"}
		if err := a.publish(t.Context(), snapshot(k, []byte("binding"), uint64(len(data))), key, data); err != nil {
			t.Fatal(err)
		}
	}
	a.mu.Lock()
	a.unknownSeals = map[string]bool{uncertain: true}
	a.sweepSeals(time.Now().Add(2 * keptTTL))
	a.mu.Unlock()
	seals := func(id string) int {
		m, _ := filepath.Glob(filepath.Join(a.Vault, "sealed", id, "*.seal"))
		return len(m)
	}
	if seals(uncertain) != 1 || seals(other) != 0 {
		t.Fatalf("uncertain %d, other %d seals left", seals(uncertain), seals(other))
	}
}
