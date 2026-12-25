package registrar

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// Local is a registrar of one Node: it commits at once, and is fresh
// while its Node is the Network's only one, as a single-Node Network's
// group is. It stands in until the consensus group replaces it.
type Local struct {
	writers sync.Mutex
	mu      sync.Mutex
	m       *Machine
	next    uint64
	// store, if set, keeps what each commit changed before it is
	// answered; alone, if set, says whether this Node is the Network's
	// only one.
	store Store
	alone func() bool
}

// Store keeps a Local's entries across restarts.
type Store interface {
	// Save keeps the entries one commit changed, a nil Value one it
	// deleted; until it returns nil the commit is not answered, and on an
	// error it is undone.
	Save(changed []Entry, rows map[string][]byte) error
}

// localEpoch is the one epoch a Local registrar commits in.
var localEpoch = consensus.Epoch{N: 1}

var _ Registrar = (*Local)(nil)

func NewLocal() *Local { return &Local{m: NewMachine(localEpoch)} }

// NewLocalFrom is a Local holding the entries store kept, keeping what it
// commits in store. alone says whether this Node is the Network's only
// one: while it is not, the Local is not fresh, as no Node is that cannot
// reach the Network's group.
func NewLocalFrom(entries []Entry, store Store, alone func() bool) (*Local, error) {
	l := NewLocal()
	l.store, l.alone = store, alone
	for _, e := range entries {
		if e.Revision.Epoch != localEpoch || e.Revision.Index == 0 || e.Value == nil {
			return nil, fmt.Errorf("registrar: kept entry %q has no local revision or no value", e.Key)
		}
		l.m.entries[e.Key] = stored{Rev: e.Revision, Value: slices.Clone(e.Value)}
		l.m.total += len(e.Key) + len(e.Value)
		l.next = max(l.next, e.Revision.Index)
		if id, ok := strings.CutPrefix(e.Key, InstancePrefix); ok {
			var v struct {
				Generation string `json:"generation"`
				Removed    bool   `json:"removed"`
			}
			if err := json.Unmarshal(e.Value, &v); err != nil {
				return nil, fmt.Errorf("registrar: kept instance %q: %w", id, err)
			}
			if !v.Removed {
				l.m.active[id] = v.Generation
			}
		}
	}
	l.m.Applied = l.next
	return l, nil
}

func (l *Local) Get(_ context.Context, key string) (Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.m.Get(key), nil
}

func (l *Local) List(_ context.Context, prefix string) ([]Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.m.List(prefix), nil
}

func (l *Local) Commit(ctx context.Context, c Command) (Revision, error) {
	result, err := l.Write(ctx, ForCaller(ctx, Proposal{Command: c, At: time.Now().UnixMilli(), Principal: "local"}))
	return result.Revision, err
}

func (l *Local) Write(ctx context.Context, proposal Proposal) (Result, error) {
	l.writers.Lock()
	defer l.writers.Unlock()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if proposal.Principal == "local" && proposal.Op == "" {
		proposal.Op = strconv.FormatUint(l.next+1, 10)
	}
	if l.store == nil {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.next++
		result := l.m.Apply(l.next, proposal)
		return result, result.Err()
	}
	// Only writers replace the published machine. Stage privately so readers
	// can still resolve the last committed generation while Save waits on State.
	next := *l.m
	next.entries = maps.Clone(l.m.entries)
	next.active = maps.Clone(l.m.active)
	next.ledger.load(l.m.ledger.list(), l.m.ledger.clock)
	next.ledger.evictions = l.m.ledger.evictions
	next.dirty = newDirty()
	result := next.Apply(l.next+1, proposal)
	changed := make([]Entry, 0, len(next.dirty.entries))
	for key := range next.dirty.entries {
		changed = append(changed, next.Get(key))
	}
	slices.SortFunc(changed, func(a, b Entry) int { return strings.Compare(a.Key, b.Key) })
	if err := l.store.Save(changed, next.changedRows(l.m)); err != nil {
		return Result{}, err
	}
	l.mu.Lock()
	l.m, l.next = &next, next.Applied
	l.mu.Unlock()
	return result, result.Err()
}

func (m *Machine) changedRows(before *Machine) map[string][]byte {
	rows := map[string][]byte{}
	for key, old := range before.ledger.entries {
		if _, ok := m.ledger.entries[key]; !ok {
			rows[strconv.FormatUint(old.Index, 10)] = nil
		}
	}
	for key, entry := range m.ledger.entries {
		old := before.ledger.entries[key]
		if entry == old {
			continue
		}
		if old.Index != 0 {
			rows[strconv.FormatUint(old.Index, 10)] = nil
		}
		rows[strconv.FormatUint(entry.Index, 10)], _ = json.Marshal(entry)
	}
	rows[metaRow], _ = json.Marshal(state{Applied: m.Applied, Clock: m.ledger.clock})
	return rows
}

func (l *Local) RestoreLedger(rows [][]byte) error {
	if len(rows) == 0 {
		return nil
	}
	var meta state
	var entries []ledgerEntry
	for _, row := range rows {
		var entry ledgerEntry
		if err := json.Unmarshal(row, &entry); err != nil {
			return err
		}
		if entry.Index == 0 {
			if meta.Applied != 0 || json.Unmarshal(row, &meta) != nil || meta.Applied == 0 {
				return ErrInvalid
			}
			continue
		}
		entries = append(entries, entry)
	}
	if meta.Applied < l.next || meta.Applied == 0 {
		return ErrInvalid
	}
	l.next, l.m.Applied = meta.Applied, meta.Applied
	l.m.ledger.load(entries, meta.Clock)
	if err := l.m.validateLedger(); err != nil {
		return err
	}
	before := *l.m
	before.ledger.entries = maps.Clone(l.m.ledger.entries)
	l.m.Reconcile(0)
	if len(l.m.dirty.ledger) > 0 && l.store != nil {
		return l.store.Save(nil, l.m.changedRows(&before))
	}
	return nil
}

func (l *Local) Fresh() bool { return l.alone == nil || l.alone() }

func (l *Local) Evictions() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.m.ledger.evictions
}

func OperationRow(row []byte) (ledgerEntry, error) {
	var entry ledgerEntry
	if err := json.Unmarshal(row, &entry); err != nil {
		return entry, err
	}
	if entry.Actor == "" {
		entry.Actor = entry.Principal
	}
	if entry.Result.Status == "" {
		entry.Result.Status = Done
		if entry.Result.Code != CodeOK {
			entry.Result.Status = Failed
		}
	}
	return entry, nil
}

// StampAge is 0 while this Node is the Network's only one, its own group,
// always current; with others it holds no stamp.
func (l *Local) StampAge() (time.Duration, bool) {
	if !l.Fresh() {
		return 0, false
	}
	return 0, true
}

// checkInstance refuses an instance entry whose value names another
// instance, or another generation than the command makes active: the
// document has one source of each.
func checkInstance(c Command) error {
	var v struct {
		ID         string `json:"id"`
		Generation string `json:"generation"`
		Removed    bool   `json:"removed"`
	}
	if err := json.Unmarshal(c.Value, &v); err != nil {
		return fmt.Errorf("registrar: an instance entry is a JSON object: %w", err)
	}
	if v.ID != c.Instance {
		return fmt.Errorf("registrar: the instance entry names instance %q, the command %q", v.ID, c.Instance)
	}
	if v.Removed != (c.Generation == "") || !v.Removed && v.Generation != c.Generation {
		return fmt.Errorf("registrar: the instance entry names generation %q, the command %q", v.Generation, c.Generation)
	}
	return nil
}
