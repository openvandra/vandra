package app

import (
	"context"
	"time"

	"github.com/openvandra/keywire/go/state"
)

// turnSpans are when the turns of the session continuing one of an
// agent's sessions ran through an endpoint, and at whose prices.
type turnSpans struct {
	session string
	// done is how many of its turns were read and need not be again: all
	// of them up to the first still running.
	done  int64
	spans []turnSpan
}

// turnSpan is from and to, in Unix milliseconds; to 0 is still running.
type turnSpan struct {
	from, to int64
	price    turnPrice
}

// spanSlack covers a record written just after its turn ended.
const spanSlack = int64(time.Second / time.Millisecond)

// at is how a request made at ms is priced: as the span it fell in
// says, else as the agent reports.
func (t *turnSpans) at(ms int64) turnPrice {
	if t == nil {
		return turnPrice{}
	}
	for _, s := range t.spans {
		if ms >= s.from && (s.to == 0 || ms <= s.to+spanSlack) {
			return s.price
		}
	}
	return turnPrice{}
}

// loadSpans brings the spans of the agents' sessions ids up to date with
// the turns recorded since they were last read.
func (l *ledger) loadSpans(ctx context.Context, a *App, ids map[string]struct{}) error {
	if len(ids) == 0 {
		return nil
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		for id := range ids {
			b, ok, err := tx.Get(natives, id)
			if err != nil {
				return err
			}
			if !ok {
				delete(l.spans, id)
				continue
			}
			t := l.spans[id]
			if t == nil || t.session != string(b) {
				t = &turnSpans{session: string(b)}
				l.spans[id] = t
			}
			if err := t.load(tx, l.book); err != nil {
				return err
			}
		}
		return nil
	})
}

// load reads the turns t's session added or ended since t.done, priced
// as book says.
func (t *turnSpans) load(tx state.Tx, book *priceBook) error {
	s, err := loadSession(tx, t.session)
	if isNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	// A running turn read before is read again, as it may have ended.
	if n := len(t.spans); n > 0 && t.spans[n-1].to == 0 {
		t.spans = t.spans[:n-1]
	}
	for n := t.done + 1; n <= s.GetTurns(); n++ {
		r, ok, err := loadTurn(tx, t.session, turnID(n))
		if err != nil {
			return err
		}
		// Only the last turn runs; an earlier one never seen to end is
		// taken to have ended as it began.
		running := n == s.GetTurns() && (!ok || r.GetOutcome() == nil)
		if price := book.turn(r); ok && price != (turnPrice{}) {
			to := max(r.GetEndedMs(), r.GetStartedMs())
			if running {
				to = 0
			}
			t.spans = append(t.spans, turnSpan{r.GetStartedMs(), to, price})
		}
		if running {
			return nil
		}
		t.done = n
	}
	return nil
}
