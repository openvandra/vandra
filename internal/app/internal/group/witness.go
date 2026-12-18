package group

import "github.com/Bowl42/vandra/internal/app/internal/consensus"

// asWitness refuses a configuration giving this Node, run as a witness,
// any role but Witness.
func (n *Node) asWitness(members []consensus.Member) error {
	if !n.cfg.Witness {
		return nil
	}
	for _, m := range members {
		if m.ID == n.cfg.Self && m.Role != consensus.Witness {
			return ErrWitnessRole
		}
	}
	return nil
}
