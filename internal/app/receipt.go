package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// Execution receipts are between 16 and 128 characters of
// [A-Za-z0-9._:-].
const (
	minReceipt = 16
	maxReceipt = 128
)

// ErrReceiptMismatch says the execution an agent answers for is not the
// turn's: a process at rest, or one running another execution.
var ErrReceiptMismatch = fmt.Errorf("%w: another execution's receipt", ErrNoTurn)

// Receipting is an Agent that acknowledges each turn with an execution
// receipt, given to ReceiptRecorder once it has persisted it against the
// running execution: before the prompt can reach the model, or as soon as
// the agent names the execution, where that is only on taking the prompt.
// It follows a turn again only while its execution holds the receipt given
// in SessionRef.Receipt, reporting it again before any other output.
type Receipting interface {
	ExecutionReceipts()
}

// ReceiptRecorder is an Output that keeps a turn's execution receipt.
type ReceiptRecorder interface {
	Receipt(id string) error
}

// ValidReceipt says whether r has an execution receipt's form.
func ValidReceipt(r string) bool {
	if len(r) < minReceipt || len(r) > maxReceipt {
		return false
	}
	for _, c := range []byte(r) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == ':':
		default:
			return false
		}
	}
	return true
}

// Receipt keeps the turn's execution receipt durably before the agent goes
// on; following a turn again, it confirms the agent answers for the same
// execution. Only the stored record gets it: saveRecord keeps it there.
func (o *output) Receipt(id string) error {
	if !ValidReceipt(id) {
		return errors.New("app: invalid execution receipt")
	}
	if o.t.reattach {
		if id != o.t.record.GetReceipt() {
			return ErrReceiptMismatch
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(o.t.ctx), endTimeout)
	defer cancel()
	return o.a.srv.Update(ctx, func(tx state.Tx) error {
		r, ok, err := loadTurn(tx, o.id, o.t.record.GetId())
		if err != nil {
			return err
		}
		if !ok || r.GetOutcome() != nil || r.GetCompaction() || r.GetWoken() {
			return errors.New("app: unexpected execution receipt")
		}
		switch r.GetReceipt() {
		case id:
			return nil
		case "":
		default:
			return errors.New("app: the turn already has another execution receipt")
		}
		// An execution was acknowledged even if the final RPC reply is lost.
		o.Submitted()
		r.Receipt = id
		return saveTurn(tx, o.id, r)
	})
}

// receiptless says whether a turn of agent, which acknowledges its turns
// with receipts, never got one: nothing then says which execution is the
// turn's, and it is not followed again.
func receiptless(agent Agent, record *apppb.Turn) bool {
	_, ok := as[Receipting](agent)
	return ok && record.GetReceipt() == "" && !record.GetCompaction() && !record.GetWoken()
}
