package app

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestReceiptForm(t *testing.T) {
	for r, ok := range map[string]bool{
		"0123456789abcdef":                true,
		"codex:0123456789abcdef.A_b-c":    true,
		strings.Repeat("a", maxReceipt):   true,
		"":                                false,
		"0123456789abcde":                 false,
		strings.Repeat("a", maxReceipt+1): false,
		"0123456789abcdef/..":             false,
		"0123456789abcdef\n":              false,
		"0123456789abcdef é":              false,
	} {
		if ValidReceipt(r) != ok {
			t.Errorf("%q valid: %v", r, !ok)
		}
	}
}

// receiptCarry is carryOn acknowledging each turn with receipt, none if
// empty, and answering a turn followed again for the execution answer.
type receiptCarry struct {
	*carryOn
	receipt, answer string
	// given is the receipt Reattach was given, "unset" if never called.
	given string
	// handoff, set, is the native session each turn moves to first; native
	// is the one Reattach was given.
	handoff, native string
	// times, set, is how many times at once Turn gives its receipt.
	times int
}

func (r *receiptCarry) ExecutionReceipts() {}

func (r *receiptCarry) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	if r.handoff != "" {
		if err := out.(HandoffBinder).BindHandoff(r.handoff); err != nil {
			return err
		}
		s.Native = r.handoff
	}
	if r.receipt != "" {
		errs := make(chan error)
		times := max(r.times, 1)
		for range times {
			go func() { errs <- out.(ReceiptRecorder).Receipt(r.receipt) }()
		}
		var failed error
		for range times {
			failed = errors.Join(failed, <-errs)
		}
		if failed != nil {
			return failed
		}
	}
	return r.gate.Turn(ctx, s, p, out)
}

func (r *receiptCarry) Reattach(ctx context.Context, s SessionRef, out Output) error {
	r.given, r.native = s.Receipt, s.Native
	if err := out.(ReceiptRecorder).Receipt(r.answer); err != nil {
		return err
	}
	return r.carryOn.Reattach(ctx, s, out)
}

func receiptFixture(t *testing.T, receipt string) (*fixture, *receiptCarry) {
	r := &receiptCarry{carryOn: &carryOn{}, receipt: receipt, answer: receipt, given: "unset"}
	f := newFixtureWith(t, func(g *gate) Agent { r.gate = g; return r })
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	return f, r
}

func TestATurnIsFollowedAgainOnTheReceiptItWasAcknowledgedWith(t *testing.T) {
	const receipt = "0123456789abcdef:first"
	f, r := receiptFixture(t, receipt)
	// Kept with the turn before the agent went on.
	if got := f.turnRecord(sid).GetReceipt(); got != receipt {
		t.Fatalf("kept receipt %q", got)
	}
	f.stopWith(ErrDetached)
	f.restart()
	f.started("reattached")
	if r.given != receipt {
		t.Fatalf("followed again on %q", r.given)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_COMPLETED" {
		t.Fatalf("last turn %s", got)
	}
}

// A turn that moved to another native session is followed there on its
// receipt; without one, as where the Node stopped in between, it is neither
// followed nor run again.
func TestATurnHandedOffIsFollowedOnlyOnItsReceipt(t *testing.T) {
	for _, receipt := range []string{"0123456789abcdef:first", ""} {
		t.Run("receipt "+receipt, func(t *testing.T) {
			r := &receiptCarry{carryOn: &carryOn{}, receipt: receipt, answer: receipt, given: "unset", handoff: "moved-to"}
			f := newFixtureWith(t, func(g *gate) Agent { r.gate = g; return r })
			create(f)
			f.must("session.send", send("hello"))
			f.started("hello")
			f.stopWith(ErrDetached)
			f.restart()
			want := "TURN_STATUS_INTERRUPTED"
			if receipt != "" {
				f.started("reattached")
				if r.given != receipt || r.native != "moved-to" {
					t.Fatalf("followed again on %q in %q", r.given, r.native)
				}
				f.agent.release <- nil
				want = "TURN_STATUS_COMPLETED"
			}
			f.waitIdle(sid)
			if got := f.lastTurn(sid); got != want || receipt == "" && r.given != "unset" || r.gate.replies.Load() != 1 {
				t.Fatalf("last turn %s, followed on %q, run %d times", got, r.given, r.gate.replies.Load())
			}
		})
	}
}

func TestAReceiptGivenManyTimesAtOnceIsKeptToTheTurnsEnd(t *testing.T) {
	const receipt = "0123456789abcdef:first"
	r := &receiptCarry{carryOn: &carryOn{}, receipt: receipt, times: 32}
	f := newFixtureWith(t, func(g *gate) Agent { r.gate = g; return r })
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	// Beside what the turn was started with.
	if got, rec := f.lastTurn(sid), f.turnRecord(sid); got != "TURN_STATUS_COMPLETED" || rec.GetReceipt() != receipt || rec.Model == nil || rec.Effort == nil {
		t.Fatalf("last turn %s, record %v", got, rec)
	}
}

func TestAnotherExecutionIsNotTheTurns(t *testing.T) {
	f, r := receiptFixture(t, "0123456789abcdef:first")
	f.stopWith(ErrDetached)
	// The process at rest for a later execution answers for that one.
	r.answer = "0123456789abcdef:later"
	f.restart()
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_INTERRUPTED" {
		t.Fatalf("last turn %s", got)
	}
}

func TestATurnNeverAcknowledgedIsNotFollowedAgain(t *testing.T) {
	f, r := receiptFixture(t, "")
	f.stopWith(ErrDetached)
	f.restart()
	f.waitIdle(sid)
	if r.given != "unset" {
		t.Fatalf("followed again on %q", r.given)
	}
	if got := f.lastTurn(sid); got != "TURN_STATUS_INTERRUPTED" {
		t.Fatalf("last turn %s", got)
	}
}

func TestAMalformedReceiptIsNotKept(t *testing.T) {
	r := &receiptCarry{carryOn: &carryOn{}, receipt: "0123456789abcdef/../x"}
	f := newFixtureWith(t, func(g *gate) Agent { r.gate = g; return r })
	create(f)
	f.must("session.send", send("hello"))
	f.waitIdle(sid)
	if got := f.lastTurn(sid); !strings.HasPrefix(got, "TURN_STATUS_FAILED") || f.turnRecord(sid).GetReceipt() != "" {
		t.Fatalf("last turn %s, receipt %q", got, f.turnRecord(sid).GetReceipt())
	}
}
