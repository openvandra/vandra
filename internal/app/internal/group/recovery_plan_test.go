package group

import (
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

func TestRecoveryRoles(t *testing.T) {
	for _, tc := range []struct {
		roles       []consensus.Role
		votes, size int
	}{
		{[]consensus.Role{consensus.Learner, consensus.Voter}, 1, 2},
		{[]consensus.Role{consensus.Learner, consensus.Witness}, 1, 1},
		{[]consensus.Role{consensus.Learner, consensus.Voter, consensus.StagedWitness}, 1, 2},
		{[]consensus.Role{consensus.Learner, consensus.Voter, consensus.Voter, consensus.Voter, consensus.Voter, consensus.Witness}, 5, 6},
	} {
		var s Survivor
		live := map[uint64]bool{}
		for i, r := range tc.roles {
			id := uint64(i + 1)
			s.Members = append(s.Members, consensus.Member{ID: id, Raft: id + 10, Role: r})
			if r.Votes() {
				s.Voters = append(s.Voters, id)
			}
			live[id] = true
		}
		var p RecoveryPlan
		if err := p.normalize(s, live, 1); err != nil {
			t.Fatal(err)
		}
		votes := 0
		for _, m := range p.Members {
			if m.Role.Votes() {
				votes++
			}
		}
		if len(p.Members) != tc.size || votes != tc.votes || p.Members[0].Role != consensus.Voter {
			t.Fatal(p.Members)
		}
	}
}

func TestRecoveryHighestConfiguration(t *testing.T) {
	s := Survivor{Node: 1, Epoch: consensus.Epoch{N: 1, Node: 1}, Conf: 5, Applied: 9, Voters: []uint64{1, 2, 3}, Floor: 2}
	for _, id := range s.Voters {
		s.Members = append(s.Members, consensus.Member{ID: id, Role: consensus.Voter, Raft: id + 10})
	}
	old := s
	old.Node, old.Conf, old.Applied = 4, 2, 4
	old.Voters = []uint64{1, 4, 5}
	p := RecoveryPlan{Survivors: []Survivor{s, old}}
	if err := p.selectSource(1); err != nil || p.Epoch.N != 3 || len(p.Members) != 1 {
		t.Fatal(p, err)
	}
	p.Survivors[0].Outgoing = slices.Clone(old.Voters)
	p.Force = true
	if err := p.selectSource(1); err != ErrEvidence {
		t.Fatal(err)
	}
}
