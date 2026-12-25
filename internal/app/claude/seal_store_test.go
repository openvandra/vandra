package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestSealedSnapshotScopeAndRecovery(t *testing.T) {
	v := t.TempDir()
	a := &Agent{Vault: v}
	k := &keptRun{ID: newID(), Group: "group", GrantID: "grant"}
	data := []byte("synthetic record")
	digest := sha256.Sum256(data)
	s := snapshot(k, []byte("binding"), uint64(len(data)))
	key := bytes.Repeat([]byte{9}, 32)
	if err := a.publish(t.Context(), s, key, data); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, a.readSeal(s, key, digest)) {
		t.Fatal("snapshot lost")
	}
	path := filepath.Join(v, "sealed", k.ID, s.name())
	blob, err := os.ReadFile(path)
	if err != nil || bytes.Contains(blob, data) || bytes.Contains(blob, key) {
		t.Fatal("invalid ciphertext")
	}
	if err := a.publish(t.Context(), s, make([]byte, 32), data); err == nil || !bytes.Equal(data, a.readSeal(s, key, digest)) {
		t.Fatal("overwrote a snapshot")
	}
	for _, field := range []string{"grant", "group", "binding", "size", "key", "digest", "header", "ciphertext", "truncated"} {
		other, d, b, secret := s, digest, bytes.Clone(blob), bytes.Clone(key)
		switch field {
		case "grant":
			other.grant += "x"
		case "group":
			other.group += "x"
		case "binding":
			other.binding[0] ^= 1
		case "size":
			other.size++
		case "key":
			secret[0] ^= 1
		case "digest":
			d[0] ^= 1
		case "header":
			b[6] ^= 1
		case "ciphertext":
			b[len(b)-1] ^= 1
		case "truncated":
			b = b[:len(b)-1]
		}
		if other.decrypt(secret, b, d) != nil {
			t.Fatalf("accepted %s", field)
		}
	}
	tmp := filepath.Join(filepath.Dir(path), ".tmp-partial")
	if err := os.WriteFile(tmp, nil, 0600); err != nil {
		t.Fatal(err)
	}
	a.sweepSeals(time.Now())
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatal("partial snapshot survived sweep")
	}
	if !bytes.Equal(data, a.readSeal(s, key, digest)) {
		t.Fatal("sweep removed authenticated snapshot")
	}
	for i := range 3 {
		s := snapshot(k, []byte{byte(i)}, uint64(len(data)))
		a.sealNative(t.Context(), k, bytes.Clone(key), data, []byte{byte(i)})
		if !bytes.Equal(data, a.readSeal(s, key, digest)) {
			t.Fatal("fresh snapshot missing")
		}
	}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*.seal"))
	if len(files) != 2 {
		t.Fatal("retention limit")
	}
	a.sweepSeals(time.Now().Add(keptTTL + time.Minute))
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("expired snapshots retained")
	}
}

func TestSealedColdResume(t *testing.T) {
	vault := t.TempDir()
	start := func() *Agent {
		a := newEngine(t)
		a.Vault = vault
		a.probed = &probeResult{account: &apppb.AgentAccount{Label: "Synthetic"}}
		return a
	}
	a := start()
	key := bytes.Repeat([]byte{42}, 32)
	turn := &apppb.BridgeTurn{SealKey: bytes.Clone(key), Conversation: "cold", Items: []*apppb.BridgeItem{user(secretMarker)}}
	held := turn.SealKey
	got := serve(t, a, turn)
	if got.err != nil || got.native == nil || !bytes.Equal(held, make([]byte, 32)) {
		t.Fatalf("checkpoint failed: %v", got.err)
	}
	a.Close()
	var b nativeBinding
	if err := json.Unmarshal(got.native.Binding, &b); err != nil {
		t.Fatal(err)
	}
	ref := got.native
	data := ref.Data
	ref.Size = uint64(len(data))
	ref.Data = nil
	scope := snapshot(&keptRun{ID: b.ID, GrantID: b.GrantID, Group: b.Group}, ref.Binding, ref.Size)
	if !bytes.Equal(a.readSeal(scope, key, b.Digest), data) {
		t.Fatal("snapshot differs from exported data")
	}
	turn.Native = ref
	turn.Items = append(turn.Items, assistant(got.text), user("continue"))
	next := start()
	// A turn without a key never opens the vault: it asks for the checkpoint.
	for i, valid := range []bool{false, false, true} {
		turn.SealKey = bytes.Clone(key)
		if i == 0 {
			turn.SealKey = nil
		}
		if i == 1 {
			turn.SealKey[0] ^= 1
		}
		needed, continued := false, false
		err := next.Serve(t.Context(), callerA, nil, turn, func(ev *apppb.BridgeEvent) error {
			if ev.GetNativeNeeded() != nil {
				needed = true
			}
			if d := ev.GetNative(); d != nil && d.Offset == ref.Size {
				continued = true
			}
			return nil
		})
		if err != nil || needed == valid || continued != valid {
			t.Fatalf("valid=%t needed=%t continued=%t err=%v", valid, needed, continued, err)
		}
	}
	if !next.bridgeRuns().Peek(b.Group, func(r *run, _ string, _ bool) bool {
		return r.origin == "sealed" && r.kept != nil && r.kept.data == nil
	}) {
		t.Fatal("cold resume lost the sealed origin or retained plaintext")
	}
}

func TestSealedDeltaFailure(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		a := newEngine(t)
		a.Vault = t.TempDir()
		a.probed = &probeResult{account: &apppb.AgentAccount{Label: "Synthetic"}}
		turn := &apppb.BridgeTurn{Conversation: "failed", Items: []*apppb.BridgeItem{user("sample")}, SealKey: bytes.Repeat([]byte{42}, 32)}
		ctx, cancel := context.WithCancel(t.Context())
		received := false
		err := a.Serve(ctx, callerA, nil, turn, func(ev *apppb.BridgeEvent) error {
			if d := ev.GetNative(); d != nil && len(d.Mac) > 0 {
				received = true
				if cancelled {
					cancel()
					return nil
				}
				return io.ErrClosedPipe
			}
			return nil
		})
		cancel()
		if !received || !cancelled && !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("missing final delta or failure: %v", err)
		}
		matches, _ := filepath.Glob(filepath.Join(a.Vault, "sealed", "*", "*.seal"))
		if len(matches) != 0 {
			t.Fatal("published failed checkpoint")
		}
	}
}

func TestSealConcurrentPublication(t *testing.T) {
	a := &Agent{Vault: t.TempDir()}
	k := &keptRun{ID: newID(), Group: "synthetic", GrantID: "fixture"}
	data := []byte("synthetic data")
	key := bytes.Repeat([]byte{8}, 32)
	binding := []byte("current")
	s := snapshot(k, binding, uint64(len(data)))
	renamed, finish, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	a.sealStep = func(point string) {
		if point == "rename" {
			close(renamed)
			<-finish
		}
	}
	go func() { defer close(done); a.sealNative(t.Context(), k, bytes.Clone(key), data, binding) }()
	select {
	case <-renamed:
	case <-done:
		t.Fatal("publisher ended before rename")
	}
	a.mu.Lock()
	a.sweepSeals(time.Now().Add(2 * keptTTL))
	early := a.readSeal(s, key, sha256.Sum256(data))
	a.mu.Unlock()
	close(finish)
	<-done
	if early != nil || !bytes.Equal(a.readSeal(s, key, sha256.Sum256(data)), data) {
		t.Fatal("sweep or read raced with publication")
	}
}

// Requests resuming one sealed run read its snapshot with the lock let go:
// only the first to take the run gets it, each read whole.
func TestOpenSealedConcurrently(t *testing.T) {
	a := &Agent{Vault: t.TempDir()}
	base := keptRun{ID: newID(), Group: "group", GrantID: "grant"}
	data := []byte("synthetic record")
	base.digest = sha256.Sum256(data)
	binding := []byte("binding")
	key := bytes.Repeat([]byte{9}, 32)
	if err := a.publish(t.Context(), snapshot(&base, binding, uint64(len(data))), key, data); err != nil {
		t.Fatal(err)
	}
	const requests = 16
	got := make(chan *keptRun, requests)
	for range requests {
		go func() {
			k := base
			turn := &apppb.BridgeTurn{SealKey: bytes.Clone(key), Native: &apppb.BridgeNative{Binding: binding, Size: uint64(len(data))}}
			a.mu.Lock()
			defer a.mu.Unlock()
			r := a.openSealed(&k, turn)
			if r != nil {
				if a.kept == nil {
					a.kept = map[string]*keptRun{}
				}
				if r.data == nil || a.kept[r.ID] != nil {
					r = nil
				} else {
					a.kept[r.ID] = r
				}
			}
			got <- r
		}()
	}
	taken := 0
	for range requests {
		if r := <-got; r != nil {
			if !bytes.Equal(r.data, data) || r.origin != "sealed" {
				t.Fatal("snapshot read wrong")
			}
			taken++
		}
	}
	if taken != 1 || len(a.idLocks) != 0 {
		t.Fatalf("%d requests took the run; %d holds left", taken, len(a.idLocks))
	}
}
