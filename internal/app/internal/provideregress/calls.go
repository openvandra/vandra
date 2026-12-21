package provideregress

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/broker"
)

var ErrPrepareFailed = errors.New("prepare_failed")

type reference struct {
	Entry    string `json:"entry"`
	Revision uint64 `json:"entry_revision"`
}

func (process *Process) refresh(ctx context.Context, entry Entry, dialect string, budget time.Duration) (json.RawMessage, error) {
	purpose, method := "status", broker.Status
	if dialect != "" {
		if !atom.MatchString(dialect) {
			return nil, ErrDenied
		}
		purpose, method = "models", broker.Models
	}
	invocation := broker.Invocation{Method: method, Start: time.Now(), Budget: budget}
	raw, err := broker.Call(ctx, &process.host.broker, invocation, func(ctx context.Context) (json.RawMessage, error) {
		live, err := process.begin(ctx, entry, purpose)
		if err == ErrLimited {
			return nil, broker.ErrBusy
		}
		if err != nil {
			return nil, broker.ErrRefused
		}
		defer live.end()
		params, _ := json.Marshal(struct {
			reference
			Context string `json:"context"`
			Dialect string `json:"dialect,omitempty"`
		}{reference{entry.ID, entry.Revision}, live.scope.Call, dialect})
		raw, err := process.link.Exchange(ctx, method, params, live.end)
		if err != nil {
			return nil, err
		}
		if !process.host.policy.Access(live.scope, [32]byte{}).permits(live.scope) {
			return nil, broker.ErrRefused
		}
		if method == broker.Models {
			_, err = DecodeModels(raw)
		} else {
			_, err = DecodeStatus(raw, time.Now())
		}
		if err != nil {
			return nil, broker.ErrInvalid
		}
		return raw, nil
	})
	switch err {
	case broker.ErrRefused:
		return nil, ErrDenied
	case broker.ErrBusy:
		return nil, ErrLimited
	}
	return raw, err
}

func (process *Process) Prepare(ctx context.Context, entry Entry, attempt Attempt, session string, eligible []Destination, pin *Destination, budget time.Duration) (Prepared, error) {
	if !entryID.MatchString(entry.ID) || !valid(attempt.ID, 128) || !atom.MatchString(attempt.Agent) || !atom.MatchString(attempt.Dialect) || !valid(attempt.Model, 128) || attempt.Effort != "" && !valid(attempt.Effort, 32) || !valid(session, 4096) || len(eligible) == 0 || len(eligible) > 4 {
		return Prepared{}, ErrPrepare
	}
	host := process.host
	scope := process.scope(entry, "prepare")
	if !host.policy.Access(scope, [32]byte{}).permits(scope) {
		return Prepared{}, ErrDenied
	}
	mac := hmac.New(sha256.New, host.key[:])
	_, _ = mac.Write([]byte(session))
	params, _ := json.Marshal(struct {
		reference
		Attempt
		Tag string `json:"session_tag"`
	}{reference{entry.ID, entry.Revision}, attempt, hex.EncodeToString(mac.Sum(nil))})
	invocation := broker.Invocation{Method: broker.Prepare, Start: time.Now(), Budget: budget}
	eligible = append([]Destination(nil), eligible...)
	if pin != nil {
		copyPin := *pin
		pin = &copyPin
	}
	result, err := broker.Call(ctx, &host.broker, invocation, func(ctx context.Context) (Prepared, error) {
		raw, err := process.link.Exchange(ctx, broker.Prepare, params, nil)
		if err != nil {
			return Prepared{}, err
		}
		result, dest, err := decodePrepare(raw, eligible, pin)
		access := host.policy.Access(scope, [32]byte{})
		if !access.permits(scope) {
			return Prepared{}, broker.ErrRefused
		}
		if err != nil {
			return Prepared{}, errors.Join(ErrPrepare, broker.ErrInvalid)
		}
		if dest.Check(ctx, access.Private) != nil {
			return Prepared{}, broker.ErrRefused
		}
		return result, nil
	})
	if ctx.Err() != nil {
		return Prepared{}, ctx.Err()
	}
	if errors.Is(err, ErrPrepare) {
		return Prepared{}, ErrPrepare
	}
	if err == broker.ErrRefused {
		return Prepared{}, ErrDenied
	}
	if err != nil {
		return Prepared{}, ErrPrepareFailed
	}
	return result, nil
}
