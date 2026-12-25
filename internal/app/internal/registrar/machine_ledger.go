package registrar

import (
	"cmp"
	"encoding/json"
	"math"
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
	Actor      string `json:"actor,omitempty"`
	Method     string `json:"method,omitempty"`
	Principal  string `json:"principal"`
	Op         string `json:"op"`
	Digest     string `json:"digest"`
	Kind       Kind   `json:"kind"`
	Key        string `json:"key"`
	Index      uint64 `json:"index"`
	At         int64  `json:"at"`
	Result     Result `json:"result"`
	Generation string `json:"generation,omitempty"`
}

func (e ledgerEntry) size() int {
	body, _ := json.Marshal(e)
	if e.Result.Status == Pending {
		return len(body) + 1536
	}
	if e.Result.Status == Unknown {
		return len(body) + 1024
	}
	return len(body)
}

func (e ledgerEntry) protected() bool {
	return e.Result.Status == Pending || e.Result.Status == Unknown
}

type opKey struct{ principal, op string }

type ledger struct {
	held          map[string]int
	reserved      int
	oldestUnknown int64
	evictions     uint64
	entries       map[opKey]ledgerEntry
	// order is every entry by the index it was applied at, oldest first.
	order    []opKey
	perPrinc map[string]int
	bytes    int
	clock    int64
}

func newLedger() ledger {
	return ledger{entries: map[opKey]ledgerEntry{}, perPrinc: map[string]int{}, held: map[string]int{}, oldestUnknown: math.MaxInt64}
}

func (l *ledger) account(entry ledgerEntry, delta int) {
	amount := delta * entry.size()
	l.bytes += amount
	if !entry.protected() {
		return
	}
	l.reserved += amount
	l.held[entry.Principal] += delta
	if l.held[entry.Principal] == 0 {
		delete(l.held, entry.Principal)
	}
	if delta > 0 && entry.Result.Status == Unknown {
		l.oldestUnknown = min(l.oldestUnknown, entry.At)
	}
}

func (l *ledger) unknownCutoff(at int64) int64 {
	return max(l.clock, at) - 7*ledgerAge
}

// get answers op's entry unless it is older than a day, by the ledger's
// clock or by at, the time of the proposal that asks: an entry past its
// age answers nothing even before it is evicted, so neither entries
// applied out of time order nor an idle ledger replay an old result.
func (l *ledger) get(principal, op string, at int64) (ledgerEntry, bool) {
	e, ok := l.entries[opKey{principal, op}]
	if !ok || e.Result.Status == Pending {
		return e, ok
	}
	if e.Result.Status == Unknown {
		return e, e.At >= l.unknownCutoff(at)
	}
	return e, e.At >= max(l.clock, at)-ledgerAge
}

// advance moves the clock toward a proposal's time, by clockStep at
// most.
func (l *ledger) advance(at int64) {
	if l.clock == 0 {
		l.clock = at
	}
	l.clock = max(l.clock, min(at, l.clock+clockStep))
}

// add records e, then evicts past the bounds.
func (l *ledger) add(e ledgerEntry, d *dirty) {
	if len(e.Key) > maxTarget {
		e.Key = "sha256:" + Command{Key: e.Key}.Digest()
	}
	k := opKey{e.Principal, e.Op}
	if _, ok := l.entries[k]; ok {
		// An expired entry the same op now replaces.
		l.evict(slices.Index(l.order, k), d)
	}
	l.entries[k] = e
	l.order = append(l.order, k)
	l.perPrinc[e.Principal]++
	l.account(e, 1)
	d.ledger[bucketOf(e.Principal+"\x00"+e.Op)] = true
	if l.perPrinc[e.Principal] > ledgerPerPrincipal {
		i := slices.IndexFunc(l.order, func(o opKey) bool { return o.principal == e.Principal && !l.entries[o].protected() })
		l.discard(i, d)
	}
	for len(l.order) > 0 {
		i := slices.IndexFunc(l.order, func(key opKey) bool { return !l.entries[key].protected() })
		if i < 0 || len(l.order) <= ledgerEntries && l.bytes <= ledgerBytes && l.entries[l.order[i]].At >= l.clock-ledgerAge {
			break
		}
		l.discard(i, d)
	}
}

func (l *ledger) discard(index int, d *dirty) {
	if l.entries[l.order[index]].At >= l.clock-ledgerAge {
		l.evictions++
	}
	l.evict(index, d)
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
	l.account(e, -1)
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
		l.account(e, 1)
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

// VisitApplied visits retained receipts in log order. Missing indexes may
// include evictions, configuration records or leader no-ops.
func (m *Machine) VisitApplied(after uint64, visit func(uint64, string) error) error {
	for _, key := range m.ledger.order {
		e := m.ledger.entries[key]
		if e.Index > after {
			if err := visit(e.Index, e.Op); err != nil {
				return err
			}
		}
	}
	return nil
}
