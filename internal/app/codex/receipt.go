package codex

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// ExecutionReceipts: a turn's receipt is derived from Codex's own thread
// and turn ids, which app-server keeps with the thread.
func (a *Agent) ExecutionReceipts() {}

// receipt is the execution receipt of Codex's turn turn of thread.
func receipt(thread, turn string) string {
	sum := sha256.Sum256([]byte(thread + "\x00" + turn))
	return "codex:" + hex.EncodeToString(sum[:16])
}

// errNoTurnID reports a turn app-server started without saying which.
var errNoTurnID = errors.New("codex: turn/start named no turn")

// acknowledge gives out the receipt of the turn app-server started.
func acknowledge(out app.Output, thread, turn string) error {
	if thread == "" || turn == "" {
		return errNoTurnID
	}
	if r, ok := out.(app.ReceiptRecorder); ok {
		return r.Receipt(receipt(thread, turn))
	}
	return nil
}

// unconfirmed is what following s's turn again fails with where the turn its
// thread runs is not known to be that one: without a receipt to hold it to,
// the thread is only known to be busy.
func unconfirmed(s app.SessionRef) error {
	if s.Receipt != "" {
		return app.ErrReceiptMismatch
	}
	return errUnnamed
}

// confirm says whether the turn s is followed again for is Codex's turn
// turn of thread, by its receipt, and gives out that receipt if it is. A
// turn without one is not checked. One listed last while app-server runs
// another, active, is not the turn followed.
func confirm(s app.SessionRef, out app.Output, thread, turn, active string) error {
	if active != "" && active != turn {
		return unconfirmed(s)
	}
	if s.Receipt == "" {
		return nil
	}
	if thread == "" || turn == "" || receipt(thread, turn) != s.Receipt {
		return app.ErrReceiptMismatch
	}
	r, ok := out.(app.ReceiptRecorder)
	if !ok {
		return app.ErrReceiptMismatch
	}
	return r.Receipt(s.Receipt)
}

// accountLater holds back the account a turn followed again reports on
// resuming its thread until the turn's receipt is confirmed: nothing of
// the turn is told before.
type accountLater struct {
	app.Output
	account      *apppb.AgentAccount
	restrictions *apppb.AgentRestrictions
	reported     bool
}

func (o *accountLater) Account(account *apppb.AgentAccount, restrictions *apppb.AgentRestrictions) error {
	o.account, o.restrictions, o.reported = account, restrictions, true
	return nil
}

// told tells out the account held back, if any.
func (o *accountLater) told(out app.Output) error {
	if !o.reported {
		return nil
	}
	return out.Account(o.account, o.restrictions)
}
