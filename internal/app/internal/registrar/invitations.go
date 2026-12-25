package registrar

import (
	"maps"
	"slices"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// A zero Raft identifies an inherited invitation. Removal consumes it
// permanently, even after compaction or a subsequent forced recovery.
type Invitation struct {
	Raft    uint64
	Removed Revision
}

func (m *Machine) Invitation(id uint64) (Invitation, bool) {
	if m.recovery == nil {
		return Invitation{}, false
	}
	v, ok := m.recovery.Invitations[id]
	return v, ok
}
func (m *Machine) PredecessorVoter(id uint64) bool {
	return m.recovery != nil && slices.Contains(m.recovery.Anchors, id)
}
func (m *Machine) BeginMembership(previous, current []consensus.Member) error {
	r := m.recovery
	if r == nil {
		return ErrInvalid
	}
	table := maps.Clone(r.Invitations)
	if table == nil {
		table = map[uint64]Invitation{}
	}
	for _, member := range previous {
		if member.Role == consensus.Voter && !slices.Contains(r.Anchors, member.ID) {
			r.Anchors = append(r.Anchors, member.ID)
		}
		if member.Role == consensus.Voter || member.Role == consensus.Learner {
			if table[member.ID].Removed == (Revision{}) {
				table[member.ID] = Invitation{}
			}
		}
	}
	slices.Sort(r.Anchors)
	if len(r.Anchors) > 256 {
		return ErrFull
	}
	r.Invitations = table
	return m.CommitMembership(m.Applied, current)
}
func (m *Machine) CommitMembership(index uint64, current []consensus.Member) error {
	if m.recovery == nil {
		return nil
	}
	table := m.recovery.Invitations
	if table == nil {
		table = map[uint64]Invitation{}
		m.recovery.Invitations = table
	}
	for id, invite := range table {
		if invite.Raft != 0 && invite.Removed == (Revision{}) && !slices.ContainsFunc(current, func(v consensus.Member) bool { return v.ID == id && v.Raft == invite.Raft }) {
			invite.Removed = Revision{Epoch: m.Epoch, Index: index}
			table[id] = invite
		}
	}
	for _, member := range current {
		if table[member.ID].Removed == (Revision{}) {
			table[member.ID] = Invitation{Raft: member.Raft}
		}
	}
	m.dirty.restrictions = true
	if len(table) > 256 || !m.fitsWire() {
		return ErrFull
	}
	return nil
}
