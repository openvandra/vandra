package group

import (
	"encoding/json"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

const maxRecoveryAudit = 16 << 20

// Retain operation identifiers, never command payloads. A zero index records
// the applied boundary of a responder. Missing peers are in the signed plan.
type lossRecord struct {
	Node    uint64
	Epoch   consensus.Epoch
	Applied uint64
	Through uint64 `json:",omitempty"`
	Index   uint64 `json:",omitempty"`
	Op      string `json:",omitempty"`
	Unknown bool   `json:",omitempty"`
}

func appendLoss(dst []byte, record lossRecord) ([]byte, error) {
	b, err := json.Marshal(record)
	if err != nil || len(dst)+len(b)+1 > maxRecoveryAudit {
		return nil, registrar.ErrFull
	}
	return append(append(dst, b...), '\n'), nil
}

// A losing sibling cannot infer which operations the winner retained from
// matching log indexes. Record the entire branch and explicitly mark gaps.
func (p *probeImage) auditFork(winner RecoveryPlan) error {
	local := p.source
	var base uint64
	// Each branch can inherit a different prefix of the common epoch.
	// Only the shorter prefix is shared.
	for j, a := range winner.Lineage {
		for k, b := range local.Lineage {
			if a.Epoch == b.Epoch && a.Creation == b.Creation {
				base = winner.Base
				if j+1 < len(winner.Lineage) {
					base = winner.Lineage[j+1].Base
				}
				if k+1 < len(local.Lineage) {
					base = min(base, local.Lineage[k+1].Base)
				}
			}
		}
	}
	if local.Applied <= base {
		return nil
	}
	m, err := registrar.DecodeMachine(p.image)
	if err != nil || m.Epoch != local.Epoch || m.Applied != local.Applied {
		return ErrEvidence
	}
	record := func(start, end uint64, op string) error {
		if end < start {
			return nil
		}
		var err error
		p.audit, err = appendLoss(p.audit, lossRecord{Node: local.Node, Epoch: local.Epoch, Applied: local.Applied, Index: start, Through: end, Op: op, Unknown: op == ""})
		return err
	}
	cursor := base
	err = m.VisitApplied(base, func(index uint64, op string) error {
		if err := record(cursor+1, index-1, ""); err != nil {
			return err
		}
		cursor = index
		return record(index, index, op)
	})
	if err != nil {
		return err
	}
	return record(cursor+1, m.Applied, "")
}
