package provideregress

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/broker"
)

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
	return broker.Call(ctx, &process.host.broker, invocation, func(ctx context.Context) (json.RawMessage, error) {
		live, err := process.begin(ctx, entry, purpose)
		if err != nil {
			return nil, broker.ErrInvalid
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
			return nil, broker.ErrInvalid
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
		if err != nil || !access.permits(scope) || dest.Check(ctx, access.Private) != nil {
			return Prepared{}, broker.ErrInvalid
		}
		return result, nil
	})
	if err == broker.ErrInvalid {
		return Prepared{}, ErrPrepare
	}
	if err != nil {
		return Prepared{}, err
	}
	return result, nil
}
