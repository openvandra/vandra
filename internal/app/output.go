package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// maxAsks bounds a turn's pending requests.
const maxAsks = 16

// output records one turn's live items and requests.
type output struct {
	a  *App
	id string
	t  *turn
}

func (o *output) Live(l Live) error {
	o.Alive()
	a, id, t := o.a, o.id, o.t
	item := l.Item.GetId()
	a.dropLive(t, item)
	if l.Replaces != "" {
		a.dropLive(t, l.Replaces)
	}
	nameImages(l.Item, func(n int) string { return liveBlob(id, n, item) }, func(name string, data []byte) bool {
		return a.keepLive(t, item, name, data)
	})
	b, err := proto.Marshal(l.Item)
	if err != nil {
		return err
	}
	replaced := l.Replaces != "" && l.Replaces != item
	if err := a.srv.Update(t.ctx, func(tx state.Tx) error {
		if replaced {
			if err := tx.Delete(live(id), l.Replaces); err != nil {
				return err
			}
		}
		return tx.Put(live(id), item, b)
	}); err != nil {
		return err
	}
	if replaced {
		delete(t.live, l.Replaces)
	}
	t.live[item] = struct{}{}
	if a.liveLogs.put(id, t, l.Item, l.Replaces) {
		a.srv.LogChanged(liveLog(id))
	}
	return a.publish(t.ctx, id, t)
}

// maxNative bounds an agent's own session id.
const maxNative = 256

func (o *output) Bind(native string) error {
	if native == "" || len(native) > maxNative {
		return errors.New("app: agent bound an invalid native id")
	}
	err := o.a.srv.Update(o.t.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, o.id)
		if err != nil {
			return err
		}
		// The agent moved on from the session it had, which is free to be
		// continued by itself again.
		if s.GetNative() != "" && s.GetNative() != native {
			if err := unbindNative(tx, s); err != nil {
				return err
			}
		}
		s.Native = native
		if err := bindNative(tx, s); err != nil {
			return err
		}
		return saveSession(tx, s)
	})
	if err == nil {
		// The transcript's file may depend on the native id.
		o.a.transcripts.forget(o.id)
	}
	return err
}

// Ask publishes r and waits until an answer is recorded on it. The answer
// is taken in a transaction of its own, so an answer whose command failed
// to commit is never delivered.
func (o *output) Ask(ctx context.Context, r *apppb.Request) (Answer, error) {
	a := o.a
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(o.t.ctx, cancel)()

	r = proto.CloneOf(r)
	r.Guest = proto.CloneOf(o.t.record.GetGuest())
	r.Id, r.SessionId, r.CreatedMs, r.Answer = requestID(o.id, r.GetId()), o.id, time.Now().UnixMilli(), nil
	wake := make(chan struct{}, 1)
	a.mu.Lock()
	if o.t.asks >= maxAsks {
		a.mu.Unlock()
		return Answer{}, errors.New("app: too many pending requests")
	}
	o.t.asks++
	a.asks[r.GetId()] = wake
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		o.t.asks--
		delete(a.asks, r.GetId())
		a.mu.Unlock()
		// Silence is measured from when the user stopped being waited on.
		o.Alive()
	}()

	b, err := proto.Marshal(r)
	if err != nil {
		return Answer{}, err
	}
	// What the agent wrote before asking, such as the prompt, is shown with
	// the request; if it cannot be read now, the next refresh shows it. Its
	// live rows are left to the turn's end: Ask may run beside Live, which
	// owns them.
	if landed, err := a.transcripts.refresh(ctx, o.id); err == nil && len(landed) > 0 {
		a.transcriptChanged(o.id)
	}
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		_, open, err := tx.Get(requests, r.GetId())
		if err != nil {
			return err
		}
		if err := tx.Put(requests, r.GetId(), b); err != nil || open {
			return err
		}
		s, err := loadSession(tx, o.id)
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		return requestOpened(tx, s, r)
	}); err != nil {
		return Answer{}, err
	}
	for {
		select {
		case <-wake:
			var got *apppb.Answer
			err := a.srv.Update(ctx, func(tx state.Tx) error {
				got = nil
				cur, ok, err := loadRequest(tx, r.GetId())
				if err != nil || !ok || cur.GetAnswer() == nil {
					return err
				}
				got = cur.GetAnswer()
				return tx.Delete(requests, r.GetId())
			})
			if err == nil && got == nil {
				continue
			}
			if err != nil {
				a.withdraw(r.GetId())
				return Answer{}, err
			}
			return Answer{Option: got.GetOptionId(), Message: got.GetMessage(), Answers: got.GetAnswers(), Start: got.GetStart(), Remember: got.GetRemember()}, nil
		case <-ctx.Done():
			a.withdraw(r.GetId())
			return Answer{}, ctx.Err()
		}
	}
}

// withdraw removes a request nobody will wait for any more, reporting it
// withdrawn unless it was already answered.
func (a *App) withdraw(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
	defer cancel()
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		r, ok, err := loadRequest(tx, id)
		if err != nil || !ok {
			return err
		}
		if err := tx.Delete(requests, id); err != nil {
			return err
		}
		if r.GetAnswer() != nil {
			return nil
		}
		s, err := loadSession(tx, r.GetSessionId())
		if err != nil && !isNotFound(err) {
			return err
		}
		return requestClosed(tx, s, r, apppb.RequestOutcome_REQUEST_OUTCOME_WITHDRAWN)
	})
}

func loadRequest(tx state.Tx, id string) (*apppb.Request, bool, error) {
	b, ok, err := tx.Get(requests, id)
	if err != nil || !ok {
		return nil, false, err
	}
	r := &apppb.Request{}
	return r, true, proto.Unmarshal(b, r)
}

// requestID names a request of session's. One the agent names itself is
// named the same each time it is asked, as again after the Node restarts,
// so that an answer sent meanwhile still finds it.
func requestID(session, agent string) string {
	if agent == "" {
		return newRequestID()
	}
	sum := sha256.Sum256([]byte(session + "\x00" + agent))
	return hex.EncodeToString(sum[:16])
}

func newRequestID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (o *output) Submitted() { o.t.submitted.Store(true) }
