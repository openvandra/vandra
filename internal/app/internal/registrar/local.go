package registrar

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// Local is the registrar of one Node: the document's state machine
// applied at once, in memory, always fresh, as a single-Node Network's
// group is. It stands in until the consensus group replaces it.
type Local struct {
	mu   sync.Mutex
	m    *Machine
	next uint64
}

// localEpoch is the one epoch a Local registrar commits in.
var localEpoch = consensus.Epoch{N: 1}

var _ Registrar = (*Local)(nil)

func NewLocal() *Local { return &Local{m: NewMachine(localEpoch)} }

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

func (l *Local) Commit(_ context.Context, c Command) (Revision, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.next++
	op := strconv.FormatUint(l.next, 10)
	res := l.m.Apply(l.next, Proposal{Op: op, Principal: "local", At: time.Now().UnixMilli(), Command: c})
	return res.Revision, res.Err()
}

func (l *Local) Fresh() bool { return true }

// StampAge is 0: a single Node is its own group, always current.
func (l *Local) StampAge() (time.Duration, bool) { return 0, true }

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
