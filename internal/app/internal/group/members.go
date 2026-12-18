package group

import (
	"cmp"
	"errors"
	"slices"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// Candidate is a Node a person may make a member.
type Candidate struct {
	ID uint64
	// Online is how long the Node was online in the last week.
	Online  float64
	Witness bool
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
		p.Members = append(p.Members, consensus.Member{ID: c.ID, Role: role})
	}
	if len(nodes) == 2 && len(witnesses) > 0 {
		p.Members = append(p.Members, consensus.Member{ID: witnesses[0].ID, Role: consensus.Witness})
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
	ErrBadMember    = errors.New("a member is listed twice, or has no known role")
)

// Validate checks a configuration against the group's rules.
func Validate(ms []consensus.Member) error {
	voters, witnesses := 0, 0
	seen := map[uint64]bool{}
	for _, m := range ms {
		if seen[m.ID] || m.ID == 0 {
			return ErrBadMember
		}
		seen[m.ID] = true
		switch m.Role {
		case consensus.Voter:
			voters++
		case consensus.Witness:
			witnesses++
		case consensus.Learner:
		default:
			return ErrBadMember
		}
	}
	switch {
	case voters+witnesses == 0 || voters == 0:
		return ErrNoVoter
	case voters+witnesses > 5 || witnesses > 1:
		return ErrTooManyVotes
	case voters == 2 && witnesses == 0:
		return ErrTwoVoters
	}
	return nil
}

func applyChange(ms []consensus.Member, c consensus.Change) []consensus.Member {
	out := slices.DeleteFunc(slices.Clone(ms), func(m consensus.Member) bool { return m.ID == c.Node })
	if !c.Remove {
		out = append(out, consensus.Member{ID: c.Node, Role: c.Role})
	}
	return out
}

// ChangeMembers makes one membership change after checking that the
// result is a valid configuration whose voters reachable now are a
// majority of it. A Node not yet a member that is to vote is added as a
// learner first and promoted once it has caught up.
func (n *Node) ChangeMembers(c consensus.Change) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	cur := n.cons.Members()
	next := applyChange(cur, c)
	if err := Validate(next); err != nil {
		return err
	}
	if !n.majority(next) {
		return ErrNoMajority
	}
	known := slices.ContainsFunc(cur, func(m consensus.Member) bool { return m.ID == c.Node })
	if !c.Remove && !known && c.Role.Votes() {
		if err := n.cons.Change(consensus.Change{Node: c.Node, Role: consensus.Learner}); err != nil {
			return err
		}
		n.promote[c.Node] = c.Role
		return nil
	}
	delete(n.promote, c.Node)
	return n.cons.Change(c)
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

// promoteCaughtUp gives a learner added to vote its role once it holds
// what this leader applied.
func (n *Node) promoteCaughtUp() {
	if !n.ready() || len(n.promote) == 0 {
		return
	}
	prog := n.cons.Progress()
	for id, role := range n.promote {
		if prog[id] < n.m.Applied {
			continue
		}
		next := applyChange(n.cons.Members(), consensus.Change{Node: id, Role: role})
		if Validate(next) != nil || !n.majority(next) {
			continue
		}
		if n.cons.Change(consensus.Change{Node: id, Role: role}) == nil {
			delete(n.promote, id)
		}
		return
	}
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
