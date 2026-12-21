package group

import (
	"encoding/json"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

const maxRecoveryAudit = 16 << 20

// Retain operation identifiers, never command payloads. A zero index records
// the applied boundary of a responder. Missing peers are in the signed plan.
type lossRecord struct {
	Node    uint64
	Epoch   consensus.Epoch
	Applied uint64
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
