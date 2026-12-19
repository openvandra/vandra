package group

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// epochsFile lists the groups this Node was ever a member of. It lives
// beside the log, not in it: a join formats the log, and a Node never
// joins or forms one of them again, as what it voted there is gone.
const epochsFile = "epochs.json"

type memberOf struct {
	Network string          `json:"network"`
	Epoch   consensus.Epoch `json:"epoch"`
}

func (n *Node) epochs() ([]memberOf, error) {
	b, err := os.ReadFile(filepath.Join(n.cfg.Dir, epochsFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var es []memberOf
	return es, json.Unmarshal(b, &es)
}

// wasMember refuses a group this Node was a member of.
func (n *Node) wasMember(e consensus.Epoch) error {
	es, err := n.epochs()
	if err != nil {
		return err
	}
	if slices.Contains(es, memberOf{n.cfg.Network, e}) {
		return consensus.ErrRemoved
	}
	return nil
}

// recordEpoch records that this Node is a member of e's group.
func (n *Node) recordEpoch(e consensus.Epoch) error {
	es, err := n.epochs()
	if err != nil {
		return err
	}
	if slices.Contains(es, memberOf{n.cfg.Network, e}) {
		return nil
	}
	b, err := json.Marshal(append(es, memberOf{n.cfg.Network, e}))
	if err != nil {
		return err
	}
	return writeSynced(filepath.Join(n.cfg.Dir, epochsFile), b)
}
