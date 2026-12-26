package app

import (
	consgroup "github.com/openvandra/vandra/internal/app/internal/group"
	"github.com/openvandra/vandra/internal/apppb"
)

// groupStatus is g as this Node's "consensus" row shows it.
func groupStatus(g *consgroup.Node) *apppb.ConsensusStatus {
	s := g.Status()
	st := &apppb.ConsensusStatus{
		Member: g.Member(), EpochN: s.Epoch.N, EpochNode: s.Epoch.Node, Role: s.Role.String(),
		Term: s.Term, Leader: s.Leader, Leads: s.Leads, Commit: s.Commit, Applied: g.Applied(),
		Fresh: g.Fresh(), Diverged: g.Diverged(), Stopped: g.Stopped(), Id: g.ID(),
	}
	if age, ok := g.StampAge(); ok {
		st.StampAgeMs = age.Milliseconds()
	}
	return st
}
