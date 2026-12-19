package group

import "github.com/Bowl42/vandra/internal/app/internal/consensus"

// asWitness refuses a configuration giving this Node, run as a witness,
// any role but Witness. One the log or a leader made may also hold it as
// a learner while it is staged, catching up before it votes: never as a
// voter. Form and Join, what a person asks, take only Witness.
func (n *Node) asWitness(members []consensus.Member, staged bool) error {
	if !n.cfg.Witness {
		return nil
	}
	for _, m := range members {
		if m.ID == n.cfg.Self && m.Role != consensus.Witness && (!staged || m.Role != consensus.Learner) {
			return ErrWitnessRole
		}
	}
	return nil
}

// witnessNode reports a Node run as a witness, by what it says of itself.
func (n *Node) witnessNode(id uint64) bool {
	return n.witnesses[id] || id == n.cfg.Self && n.cfg.Witness
}
