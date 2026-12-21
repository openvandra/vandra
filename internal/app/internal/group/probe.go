package group

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

const pageSize = 256 << 10

type tailSource interface {
	PinTail() (uint64, func(uint64, int) ([]consensus.Entry, uint64, error))
	VoterSets() ([]uint64, []uint64)
}

type cut struct {
	Run                       string
	Applied, Conf, Tail, Held uint64
	Epoch                     consensus.Epoch
}

type probeImage struct {
	source      Survivor
	cut         cut
	image, held []byte
	owner       uint64
	nonce       string
	expires     time.Time
}

type reservation struct {
	Attempt string
	Epoch   consensus.Epoch
	Raft    uint64
	Key     []byte
	Plan    [32]byte
	Expires int64
}

type recoveryState struct {
	busy, scanning bool
	probe          *probeImage
	preview        *RecoveryPlan
	key            ed25519.PrivateKey
	until          time.Time
	reservations   map[uint64]reservation
}

func (n *Node) cutLocked() cut {
	p, ok := n.cons.(tailSource)
	if !ok || n.m == nil || n.failed != nil {
		return cut{}
	}
	version, _ := p.PinTail()
	return cut{n.incarnation, n.m.Applied, n.cons.Status().Conf, version, n.local.version, n.m.Epoch}
}

func (n *Node) capture(ctx context.Context, from uint64, nonce string) (*probeImage, error) {
	n.mu.Lock()
	if n.repair.scanning {
		n.mu.Unlock()
		return nil, consensus.ErrBusy
	}
	if n.m == nil {
		n.mu.Unlock()
		return nil, ErrNotMember
	}
	p, ok := n.cons.(tailSource)
	if !ok || n.failed != nil || n.join != nil {
		n.mu.Unlock()
		return nil, ErrEvidence
	}
	_, scan := p.PinTail()
	if scan == nil {
		n.mu.Unlock()
		return nil, ErrEvidence
	}
	ms := n.cons.Members()
	if len(ms) > maxPeers || !slices.ContainsFunc(ms, func(m consensus.Member) bool { return m.ID == from }) {
		n.mu.Unlock()
		return nil, ErrEvidence
	}
	slices.SortFunc(ms, func(a, b consensus.Member) int { return cmp.Compare(a.ID, b.ID) })
	voters, out := p.VoterSets()
	n.local.mu.Lock()
	token := n.cutLocked()
	h := n.local.held
	uncertain := n.local.uncertain
	n.local.mu.Unlock()
	if uncertain {
		n.mu.Unlock()
		return nil, ErrEvidence
	}
	image := n.m.Encode()
	committed := n.m.Restrictions()
	n.repair.scanning = true
	n.mu.Unlock()
	defer func() { n.mu.Lock(); n.repair.scanning = false; n.mu.Unlock() }()
	if len(image) > 16<<20 {
		return nil, registrar.ErrFull
	}
	s := Survivor{Node: n.cfg.Self, Epoch: token.Epoch, Applied: token.Applied, Conf: token.Conf, Members: ms, Voters: voters, Outgoing: out, Image: sha256.Sum256(image)}
	// Bind source values separately, including those hidden by a higher hi.
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode(h); err != nil {
		return nil, err
	}
	if code := committed.Merge(h); code != registrar.CodeOK {
		return nil, (registrar.Result{Code: code}).Err()
	}
	for cursor := token.Applied; ; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, next, err := scan(cursor, 64)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			s.UnknownThrough = e.Index
			if err := json.NewEncoder(hash).Encode(e); err != nil {
				return nil, err
			}
			proposal, ok := registrar.DecodeProposal(e.Data)
			if !ok || proposal.Command.Kind != registrar.KindRestrict {
				continue
			}
			c := proposal.Command
			var d registrar.Delta
			if json.Unmarshal(c.Value, &d) != nil {
				return nil, ErrEvidence
			}
			var code string
			if d.Record == nil || d.Record.Effect == "isolate" {
				code = committed.MergeIsolation(c.Instance, c.Generation, d.Evidence, d.Record)
			} else {
				code = committed.Hold(*d.Record)
			}
			if code != registrar.CodeOK {
				return nil, (registrar.Result{Code: code}).Err()
			}
		}
		if next == 0 {
			break
		}
		if next <= cursor {
			return nil, ErrEvidence
		}
		cursor = next
	}
	copy(s.Tail[:], hash.Sum(nil))
	b, err := json.Marshal(committed)
	if err != nil || len(b) > 9<<20 {
		return nil, registrar.ErrFull
	}
	s.Restrictions = sha256.Sum256(b)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.local.mu.Lock()
	defer n.local.mu.Unlock()
	if token != n.cutLocked() {
		return nil, ErrChanged
	}
	for creator, res := range n.repair.reservations {
		if creator != from && (res.Plan != [32]byte{} || res.Expires > time.Now().UnixMilli()) {
			s.Floor = max(s.Floor, res.Epoch.N)
		}
	}
	answer := &probeImage{source: s, cut: token, image: image, held: b, owner: from, nonce: nonce, expires: time.Now().Add(2 * time.Minute)}
	n.repair.probe = answer
	return answer, nil
}
