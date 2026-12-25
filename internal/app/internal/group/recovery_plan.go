package group

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

const maxPeers = 256

var (
	ErrMajorityReachable = errors.New("group: recovery requires explicit force while a majority is reachable")
	ErrEvidence          = errors.New("group: incomplete or inconsistent recovery evidence")
	ErrChanged           = errors.New("group: recovery evidence changed")
)

type RecoveryRequest struct {
	Principal, Op string
	Force         bool
}

type RecoveryPlan struct {
	ForkAudit [32]byte `json:",omitempty"`
	Serial    uint64
	Lineage   []ancestor
	RecoveryRequest
	Network, Attempt   string
	Epoch, Predecessor consensus.Epoch
	Base, Source       uint64
	Members            []consensus.Member
	Missing            map[uint64]int64
	Survivors          []Survivor
	Public             []byte
	Image              [32]byte
}

type Survivor struct {
	Configuration                             string `json:",omitempty"`
	Lineage                                   []ancestor
	Node                                      uint64
	Epoch                                     consensus.Epoch
	Applied, Conf, Floor                      uint64
	Members                                   []consensus.Member
	Voters, Outgoing                          []uint64
	Image, Restrictions, Tail, History, Audit [32]byte
	UnknownThrough                            uint64
	Nonmember                                 bool
}

func digest(v any) [32]byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return sha256.Sum256(b)
}

func (p RecoveryPlan) Digest() [32]byte { return digest(p) }

func (p *RecoveryPlan) selectSource(self uint64) error {
	configs := map[consensus.Epoch]Survivor{}
	live := map[uint64]bool{}
	var best Survivor
	var floor uint64
	for _, s := range p.Survivors {
		if s.Nonmember {
			continue
		}
		if s.Node == 0 || live[s.Node] || s.Epoch.N == 0 || len(s.Members) > maxPeers || len(s.Voters) == 0 {
			return ErrEvidence
		}
		live[s.Node] = true
		floor = max(floor, s.Floor, s.Epoch.N)
		old, ok := configs[s.Epoch]
		if !ok || old.Conf < s.Conf {
			configs[s.Epoch] = s
		}
		if best.Epoch.Less(s.Epoch) || s.Epoch == best.Epoch && (s.Applied > best.Applied || s.Applied == best.Applied && s.Node == self) {
			best = s
		}
	}
	if !live[self] || floor >= ^uint64(0)-1 {
		return ErrEvidence
	}
	for _, s := range p.Survivors {
		if s.Nonmember {
			continue
		}
		c := configs[s.Epoch]
		if c.Conf == s.Conf && (!slices.Equal(c.Members, s.Members) || !slices.Equal(c.Voters, s.Voters) || !slices.Equal(c.Outgoing, s.Outgoing)) {
			return ErrEvidence
		}
		if best.Epoch == s.Epoch && best.Applied == s.Applied && best.Image != s.Image {
			return ErrEvidence
		}
	}
	for _, c := range configs {
		for _, ids := range [][]uint64{c.Voters, c.Outgoing} {
			up := 0
			for _, id := range ids {
				if live[id] {
					up++
				}
			}
			if len(c.Outgoing) > 0 && up != len(ids) {
				return ErrEvidence
			}
			if 2*up > len(ids) && !p.Force {
				return ErrMajorityReachable
			}
		}
	}
	p.Source, p.Predecessor, p.Base = best.Node, best.Epoch, best.Applied
	p.Lineage = slices.Clone(best.Lineage)
	p.Epoch = consensus.Epoch{N: floor + 1, Node: self}
	return p.normalize(configs[best.Epoch], live, self)
}

func (p *RecoveryPlan) normalize(c Survivor, live map[uint64]bool, self uint64) error {
	var regular []consensus.Member
	var witness consensus.Member
	for _, m := range c.Members {
		if !live[m.ID] || m.Role == consensus.StagedWitness {
			continue
		}
		if m.Role == consensus.Witness {
			if slices.Contains(c.Voters, m.ID) {
				witness = m
			}
			continue
		}
		if m.Role.Votes() && !slices.Contains(c.Voters, m.ID) {
			continue
		}
		if m.ID == self {
			m.Role = consensus.Voter
		}
		regular = append(regular, m)
	}
	slices.SortFunc(regular, func(a, b consensus.Member) int { return cmp.Compare(a.ID, b.ID) })
	if !slices.ContainsFunc(regular, func(m consensus.Member) bool { return m.ID == self }) {
		return ErrNoVoter
	}
	votes := 1
	for _, m := range regular {
		if m.ID != self && m.Role == consensus.Voter {
			votes++
		}
	}
	limit := min(5, votes)
	if witness.ID != 0 && votes >= 2 {
		limit = min(4, votes)
		regular = append(regular, witness)
	} else if votes == 2 {
		limit = 1
	}
	for i, m := range regular {
		if m.ID != self && m.Role == consensus.Voter {
			if limit == 1 {
				regular[i].Role = consensus.Learner
			} else {
				limit--
			}
		}
	}
	p.Members = regular
	return Validate(p.Members)
}

func (p RecoveryPlan) validate() error {
	for i, a := range p.Lineage {
		if a.Creation == [32]byte{} || a.Epoch.N == 0 || i > 0 && a.Epoch.N <= p.Lineage[i-1].Epoch.N {
			return ErrEvidence
		}
	}
	if len(p.Lineage) == 0 || len(p.Lineage) > 64 || len(p.Survivors) == 0 || len(p.Survivors)+len(p.Missing) > maxPeers || p.Lineage[len(p.Lineage)-1].Epoch != p.Predecessor || !slices.ContainsFunc(p.Survivors, func(s Survivor) bool {
		return s.Node == p.Source && s.Epoch == p.Predecessor && s.Applied == p.Base && slices.Equal(s.Lineage, p.Lineage)
	}) {
		return ErrEvidence
	}
	if p.Network == "" || p.Attempt == "" || p.Principal == "" || p.Op == "" || len(p.Op) > registrar.MaxOp || len(p.Principal) > registrar.MaxOp || p.Epoch.N <= p.Predecessor.N || p.Epoch.N == ^uint64(0) || len(p.Members) > maxPeers || !slices.ContainsFunc(p.Members, func(m consensus.Member) bool { return m.ID == p.Epoch.Node && m.Role == consensus.Voter }) {
		return ErrEvidence
	}
	return Validate(p.Members)
}

// Keep one full winning configuration. Each observation still commits to
// its entire original configuration and lineage, including older revisions.
func (p *RecoveryPlan) compactEvidence() {
	latest := -1
	for i, s := range p.Survivors {
		if s.Epoch == p.Predecessor && (latest < 0 || s.Conf > p.Survivors[latest].Conf) {
			latest = i
		}
	}
	for i := range p.Survivors {
		s := &p.Survivors[i]
		h := digest([]any{s.Members, s.Voters, s.Outgoing, s.Lineage})
		s.Configuration = hex.EncodeToString(h[:])
		if i != latest {
			s.Members = nil
			s.Voters = nil
			s.Outgoing = nil
		}
		if s.Node != p.Source {
			s.Lineage = nil
		}
	}
}
