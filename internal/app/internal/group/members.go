package group

import (
	"cmp"
	"errors"
	"slices"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// Candidate is a Node a person may make a member.
type Candidate struct {
	ID uint64
	// Online is how long the Node was online in the last week.
	Online  float64
	Witness bool
	// Raft is the raft id the Node drew to form under (FormRaftID).
	Raft uint64
}

// Plan is a recommended configuration and what it costs.
type Plan struct {
	Members []consensus.Member
	// Warning states what the configuration cannot survive.
	Warning string
	// AddWitness recommends adding a witness.
	AddWitness bool
}

// NoWitnessCost is what a two-Node Network without a witness gives up.
const NoWitnessCost = "without a witness, writes stop while the voter is down or asleep and only restrictions work; " +
	"if the voter is lost, writes it confirmed can be lost and a person must recover"

// Recommend picks voters among the Nodes online longest.
func Recommend(cands []Candidate) Plan {
	var nodes, witnesses []Candidate
	for _, c := range cands {
		if c.Witness {
			witnesses = append(witnesses, c)
		} else {
			nodes = append(nodes, c)
		}
	}
	slices.SortStableFunc(nodes, func(a, b Candidate) int { return cmp.Compare(b.Online, a.Online) })
	voters := 0
	switch {
	case len(nodes) <= 1:
		voters = len(nodes)
	case len(nodes) == 2 && len(witnesses) > 0:
		voters = 2
	case len(nodes) == 2:
		voters = 1
	case len(nodes) < 5:
		voters = 3
	default:
		voters = 5
	}
	var p Plan
	for i, c := range nodes {
		role := consensus.Learner
		if i < voters {
			role = consensus.Voter
		}
		p.Members = append(p.Members, consensus.Member{ID: c.ID, Raft: c.Raft, Role: role})
	}
	if len(nodes) == 2 && len(witnesses) > 0 {
		p.Members = append(p.Members, consensus.Member{ID: witnesses[0].ID, Raft: witnesses[0].Raft, Role: consensus.Witness})
	}
	if len(nodes) == 2 && len(witnesses) == 0 {
		p.AddWitness, p.Warning = true, NoWitnessCost
	}
	return p
}

// Configuration errors.
var (
	ErrTwoVoters    = errors.New("two voters without a witness: either one down stops writes; use one voter and a learner, or add a witness")
	ErrTooManyVotes = errors.New("at most 5 voters, at most one of them a witness")
	ErrNoVoter      = errors.New("a group needs a voter")
	ErrNoMajority   = errors.New("the reachable voters would not be a majority of the new configuration")
	ErrBadMember    = errors.New("a member is listed twice, has no known role, or has no valid raft id")
	// ErrRaftIDBound gives a Node a raft id the configuration binds to
	// another Node.
	ErrRaftIDBound = errors.New("the configuration binds that raft id to another Node: a Node is added under the raft id its own join drew")
	// ErrVoterRaftID gives a voter or a witness another raft id.
	ErrVoterRaftID = errors.New("a voter keeps its raft id: remove it, and add its Node again under the raft id its new join drew")
	// ErrWitnessRole gives a Node run as a witness, or a witness being
	// staged, a role but Witness.
	ErrWitnessRole = errors.New("a Node run as a witness may only be a witness member")
)

// Validate checks a configuration against the group's rules. Replacing
// a witness, the new one is staged while the old one still votes: a
// configuration may hold one of each.
func Validate(ms []consensus.Member) error {
	voters, witnesses, staged := 0, 0, 0
	seen, rafts := map[uint64]bool{}, map[uint64]bool{}
	for _, m := range ms {
		if seen[m.ID] || rafts[m.Raft] || m.ID == 0 || !consensus.ValidRaftID(m.Raft) {
			return ErrBadMember
		}
		seen[m.ID], rafts[m.Raft] = true, true
		switch m.Role {
		case consensus.Voter:
			voters++
		case consensus.Witness:
			witnesses++
		case consensus.StagedWitness:
			staged++
		case consensus.Learner:
		default:
			return ErrBadMember
		}
	}
	switch {
	case voters+witnesses == 0 || voters == 0:
		return ErrNoVoter
	case voters+witnesses > 5 || witnesses > 1 || staged > 1:
		return ErrTooManyVotes
	case voters == 2 && witnesses == 0:
		return ErrTwoVoters
	}
	return nil
}

// applyChange gives c's Node its role and the raft id the change
// records; a member the change names none for keeps its own.
func applyChange(ms []consensus.Member, c consensus.Change) []consensus.Member {
	raft := c.Raft
	if i := slices.IndexFunc(ms, func(m consensus.Member) bool { return m.ID == c.Node }); i >= 0 && raft == 0 {
		raft = ms[i].Raft
	}
	out := slices.DeleteFunc(slices.Clone(ms), func(m consensus.Member) bool { return m.ID == c.Node })
	if !c.Remove {
		out = append(out, consensus.Member{ID: c.Node, Raft: raft, Role: c.Role})
	}
	return out
}

// majority reports whether the voters of ms this Node heard from lately,
// itself included, are a majority of them.
func (n *Node) majority(ms []consensus.Member) bool {
	voters, up := 0, 0
	now := n.cfg.Clock.Now()
	for _, m := range ms {
		if !m.Role.Votes() {
			continue
		}
		voters++
		if t, ok := n.heard[m.ID]; m.ID == n.cfg.Self || ok && now-t < heardWithin {
			up++
		}
	}
	return 2*up > voters
}

// witnessHandOver moves leadership from a witness to a Node voter once
// that voter has caught up: a witness leads only to keep the group going.
func (n *Node) witnessHandOver() {
	if n.cons.Status().Role != consensus.Witness || !n.ready() {
		return
	}
	prog := n.cons.Progress()
	now := n.cfg.Clock.Now()
	for _, m := range n.cons.Members() {
		if t, ok := n.heard[m.ID]; m.Role == consensus.Voter && prog[m.ID] >= n.m.Applied && ok && now-t < heardWithin {
			_ = n.cons.Transfer(m.ID)
			return
		}
	}
}
