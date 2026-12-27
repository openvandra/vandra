package registrar

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// rows is a store holding one collection.
type rows map[string][]byte

func (r rows) Put(_, id string, data []byte) error {
	r[id] = append([]byte(nil), data...)
	return nil
}
func (r rows) Delete(_, id string) error { delete(r, id); return nil }
func (r rows) Drop(string) error         { clear(r); return nil }

var epoch1 = consensus.Epoch{N: 1, Node: 7}

func instanceCmd(m *Machine, id, gen string) Command {
	return Command{Kind: KindInstance, Key: InstancePrefix + id, IfRevision: m.Get(InstancePrefix + id).Revision,
		Value: []byte(`{"id":"` + id + `","generation":"` + gen + `"}`), Instance: id, Generation: gen}
}

// script applies a mix of writes, conflicts, reinstalls and ends, large
// enough to split buckets into several rows, flushing as it goes.
func script(t *testing.T, m *Machine, store rows) {
	t.Helper()
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	i := uint64(0)
	apply := func(op string, c Command) Result {
		i++
		r := m.Apply(i, Proposal{Op: op, Principal: "p" + op[:1], At: at + int64(i), Command: c})
		if store != nil && i%7 == 0 {
			if err := m.Flush(store); err != nil {
				t.Fatal(err)
			}
		}
		return r
	}
	// Six large entries in one bucket split it over rows.
	big := strings.Repeat("v", 60<<10)
	for n, k := 0, 0; n < 6; k++ {
		if key := fmt.Sprint("big/", k); bucketOf(key) == 0 {
			apply(fmt.Sprint("a", n), Command{Kind: KindPut, Key: key, Value: []byte(big)})
			n++
		}
	}
	for _, gen := range []string{"g1", "g2"} {
		apply("i"+gen, instanceCmd(m, "x", gen))
		rev := m.Get(InstancePrefix + "x").Revision
		for n := range 5 {
			apply(fmt.Sprint("g", gen, n), Command{Kind: KindGrant, Key: GrantPrefix("x", gen) + fmt.Sprint("p", n), Value: []byte("g"), Instance: "x", Generation: gen, IfRevision: rev})
		}
	}
	apply("e1", Command{Kind: KindEnd, Key: GrantPrefix("x", "g2") + "p1", Instance: "x", Generation: "g2", IfRevision: m.Get(InstancePrefix + "x").Revision})
	apply("c1", Command{Kind: KindPut, Key: "small", Value: []byte("stale")})
	apply("a0", Command{Kind: KindPut, Key: "small", Value: []byte("other")})
	if store != nil {
		if err := m.Flush(store); err != nil {
			t.Fatal(err)
		}
	}
}

// Every Node that applies the same log holds the same state, and so does
// one that loads it back from its rows or from a snapshot.
func TestReplicasAgreeAndReload(t *testing.T) {
	a, b := NewMachine(epoch1), NewMachine(epoch1)
	store := rows{}
	script(t, a, store)
	script(t, b, nil)
	if a.Hash() != b.Hash() {
		t.Fatal("two replicas of the same log differ")
	}
	if a.chunks["e00"] < 2 {
		t.Fatalf("the bucket of large entries is %d rows", a.chunks["e00"])
	}
	loaded, ok, err := LoadMachine(store)
	if err != nil || !ok {
		t.Fatalf("load: %v %v", ok, err)
	}
	if loaded.Hash() != a.Hash() || loaded.Applied != a.Applied || loaded.total != a.total {
		t.Fatal("rows reload to another state")
	}
	snap, err := DecodeMachine(a.Encode())
	if err != nil || snap.Hash() != a.Hash() {
		t.Fatalf("snapshot decodes to another state: %v", err)
	}
	saved := rows{}
	if err := snap.Save(saved); err != nil {
		t.Fatal(err)
	}
	if again, _, _ := LoadMachine(saved); again.Hash() != a.Hash() {
		t.Fatal("a saved snapshot reloads to another state")
	}
	if e := loaded.Get(GrantPrefix("x", "g1") + "p0"); e.Revision != (Revision{}) {
		t.Fatal("a reinstall kept the old generation's grant")
	}
	if e := loaded.Get(GrantPrefix("x", "g2") + "p1"); e.Revision != (Revision{}) {
		t.Fatal("an end kept its grant")
	}
}

// A retry is answered from the ledger without applying twice; the same
// op with another command is a conflict.
func TestLedgerAnswersRetries(t *testing.T) {
	m := NewMachine(epoch1)
	c := Command{Kind: KindPut, Key: "k", Value: []byte("1")}
	first := m.Apply(1, Proposal{Op: "o", Principal: "p", At: 1, Command: c})
	if first.Code != CodeOK {
		t.Fatal(first)
	}
	again := m.Apply(2, Proposal{Op: "o", Principal: "p", At: 2, Command: c})
	if again != first || m.Get("k").Revision != first.Revision {
		t.Fatalf("a retry applied again: %+v, entry at %+v", again, m.Get("k").Revision)
	}
	other := m.Apply(3, Proposal{Op: "o", Principal: "p", At: 3, Command: Command{Kind: KindPut, Key: "k", IfRevision: first.Revision, Value: []byte("2")}})
	if !errors.Is(other.Err(), ErrOpConflict) || string(m.Get("k").Value) != "1" {
		t.Fatalf("the same op with another command: %+v", other)
	}
	if r := m.Apply(4, Proposal{Op: "o", Principal: "q", At: 4, Command: c}); r.Code != CodeConflict {
		t.Fatalf("another principal's op is its own: %+v", r)
	}
}

func TestLedgerBounds(t *testing.T) {
	m := NewMachine(epoch1)
	i := uint64(0)
	put := func(principal, op string, at int64) {
		i++
		m.Apply(i, Proposal{Op: op, Principal: principal, At: at, Command: Command{Kind: KindPut, Key: "k" + op, Value: []byte("v")}})
	}
	put("quiet", "q", 0)
	for n := range ledgerPerPrincipal + 1 {
		put("busy", fmt.Sprint(n), 1)
	}
	if _, _, ok := m.Op("busy", "0", 0); ok {
		t.Fatal("a principal kept more than its bound")
	}
	if _, _, ok := m.Op("quiet", "q", 0); !ok {
		t.Fatal("one principal's writes evicted another's")
	}
	// A clock far ahead moves the ledger's by an hour at most.
	put("skewed", "s", ledgerAge*10)
	if _, _, ok := m.Op("quiet", "q", 0); !ok {
		t.Fatal("one proposal from a clock far ahead evicted everyone")
	}
	for h := range 26 {
		put("skewed", fmt.Sprint("t", h), int64(h+1)*clockStep)
	}
	if _, _, ok := m.Op("quiet", "q", 0); ok {
		t.Fatal("an entry older than a day was kept")
	}
}

func TestRecoveryManifestCorruption(t *testing.T) {
	for _, bad := range []string{"missing-p00", "missing-h00", "missing-r00", "p00", "r00", "negative", "extra", "oversize", "duplicate"} {
		m := NewMachine(epoch1)
		store := rows{}
		if err := m.Save(store); err != nil {
			t.Fatal(err)
		}
		switch bad {
		case "missing-p00", "missing-h00", "missing-r00":
			name := bad[len("missing-"):]
			delete(m.chunks, name)
			delete(store, name+"/0")
		case "negative":
			m.chunks["p00"] = -1
		case "extra":
			store["r00/1"] = []byte{1}
		case "oversize":
			store["p00/0"] = make([]byte, chunkSize+1)
		case "duplicate":
			name := fmt.Sprintf("e%02x", bucketOf("k"))
			m.chunks[name] = 1
			store[name+"/0"], _ = json.Marshal([]keyed{{Key: "k"}, {Key: "k"}})
		default:
			m.chunks[bad] = 0
		}
		if err := m.putMeta(store); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := LoadMachine(store); ok || err == nil {
			t.Fatal(bad)
		}
	}
}

func TestStoredGenerationTracksReplacement(t *testing.T) {
	m := NewMachine(epoch1)
	store := rows{}
	get := func(collection, id string) ([]byte, bool, error) {
		b, ok := store[id]
		return b, ok && collection == Collection, nil
	}
	if _, err := StoredGeneration(get, "x"); !errors.Is(err, ErrUnavailable) {
		t.Fatal("read a missing control document")
	}
	for i, gen := range []string{"g1", "g2"} {
		p := Proposal{Op: gen, Principal: "member", At: int64(i + 1), Command: instanceCmd(m, "x", gen)}
		if err := m.Apply(uint64(i+1), p).Err(); err != nil {
			t.Fatal(err)
		}
		if err := m.Flush(store); err != nil {
			t.Fatal(err)
		}
		if got, err := StoredGeneration(get, "x"); err != nil || got != gen {
			t.Fatalf("got %q, %v, want %q", got, err, gen)
		}
	}
}
