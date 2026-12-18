package registrar

import (
	"cmp"
	"slices"
	"time"
)

// Bounds of the registrar's operation ledger: per principal, the smaller
// of 24 hours and 1024 ops; in all, 16 384 entries and 4 MiB. The oldest
// entry goes first. Retention counts on the proposals' own times, so
// every Node evicts the same entries at the same index.
const (
	ledgerPerPrincipal = 1024
	ledgerEntries      = 16384
	ledgerBytes        = 4 << 20
	ledgerAge          = int64(24 * time.Hour / time.Millisecond)
	// clockStep bounds how far one proposal's time may move the ledger's
	// clock, so a Node whose clock runs ahead cannot evict everyone's
	// entries at once.
	clockStep = int64(time.Hour / time.Millisecond)
	// MaxOp bounds an op id and a principal.
	MaxOp = 128
	// maxTarget is the longest target kept as is; a longer one is kept
	// as its digest.
	maxTarget = 256
)

type ledgerEntry struct {
	Principal string `json:"principal"`
	Op        string `json:"op"`
	Digest    string `json:"digest"`
	Kind      Kind   `json:"kind"`
	Key       string `json:"key"`
	Index     uint64 `json:"index"`
	At        int64  `json:"at"`
	Result    Result `json:"result"`
}

func (e ledgerEntry) size() int {
	return len(e.Principal) + len(e.Op) + len(e.Digest) + len(e.Kind) + len(e.Key) + 64
}

type opKey struct{ principal, op string }

type ledger struct {
	entries map[opKey]ledgerEntry
	// order is every entry by the index it was applied at, oldest first.
	order    []opKey
	perPrinc map[string]int
	bytes    int
	clock    int64
}

func newLedger() ledger {
	return ledger{entries: map[opKey]ledgerEntry{}, perPrinc: map[string]int{}}
}

func (l *ledger) get(principal, op string) (ledgerEntry, bool) {
	e, ok := l.entries[opKey{principal, op}]
	return e, ok
}

// add records e, then evicts past the bounds.
func (l *ledger) add(e ledgerEntry, d *dirty) {
	if len(e.Key) > maxTarget {
		e.Key = "sha256:" + Command{Key: e.Key}.Digest()
	}
	k := opKey{e.Principal, e.Op}
	l.entries[k] = e
	l.order = append(l.order, k)
	l.perPrinc[e.Principal]++
	l.bytes += e.size()
	d.ledger[bucketOf(e.Principal+"\x00"+e.Op)] = true
	if l.clock == 0 {
		l.clock = e.At
	}
	l.clock = max(l.clock, min(e.At, l.clock+clockStep))
	if l.perPrinc[e.Principal] > ledgerPerPrincipal {
		i := slices.IndexFunc(l.order, func(o opKey) bool { return o.principal == e.Principal })
		l.evict(i, d)
	}
	for len(l.order) > 0 {
		first := l.entries[l.order[0]]
		if len(l.order) <= ledgerEntries && l.bytes <= ledgerBytes && first.At >= l.clock-ledgerAge {
			break
		}
		l.evict(0, d)
	}
}

func (l *ledger) evict(i int, d *dirty) {
	k := l.order[i]
	e := l.entries[k]
	delete(l.entries, k)
	if i == 0 {
		l.order = l.order[1:]
	} else {
		l.order = slices.Delete(l.order, i, i+1)
	}
	if l.perPrinc[k.principal]--; l.perPrinc[k.principal] == 0 {
		delete(l.perPrinc, k.principal)
	}
	l.bytes -= e.size()
	d.ledger[bucketOf(k.principal+"\x00"+k.op)] = true
}

// load rebuilds the indexes from entries in any order.
func (l *ledger) load(es []ledgerEntry, clock int64) {
	slices.SortFunc(es, func(a, b ledgerEntry) int { return cmp.Compare(a.Index, b.Index) })
	*l = newLedger()
	l.clock = clock
	for _, e := range es {
		k := opKey{e.Principal, e.Op}
		l.entries[k] = e
		l.order = append(l.order, k)
		l.perPrinc[e.Principal]++
		l.bytes += e.size()
	}
}

// list is every entry, oldest first.
func (l *ledger) list() []ledgerEntry {
	out := make([]ledgerEntry, 0, len(l.order))
	for _, k := range l.order {
		out = append(out, l.entries[k])
	}
	return out
}
