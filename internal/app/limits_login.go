package app

import (
	"errors"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

var (
	ErrOAuthExpired = errors.New("OAuth token expired")
	ErrOAuthRevoked = errors.New("OAuth token revoked")
)

const planLoginKey = "plan-login/"

func clearLocalPlan(tx state.Tx, id string) error {
	if err := tx.Delete(sharePrivate, planLoginKey+id); err != nil {
		return err
	}
	return tx.Delete(limits, id)
}

func turnLogin(status apppb.TurnStatus, usage *apppb.TurnUsage, err error) apppb.PlanLogin_Status {
	switch {
	case errors.Is(err, ErrOAuthExpired):
		return apppb.PlanLogin_expired
	case errors.Is(err, ErrOAuthRevoked):
		return apppb.PlanLogin_revoked
	case status == apppb.TurnStatus_TURN_STATUS_FAILED:
		return apppb.PlanLogin_unknown
	case err == nil && status == apppb.TurnStatus_TURN_STATUS_COMPLETED && usage.GetRequests() > 0 && usage.GetOutput() > 0:
		return apppb.PlanLogin_valid
	}
	return apppb.PlanLogin_STATUS_UNSPECIFIED
}

// A missing row permits the first successful turn. An unreadable row
// may contain a newer denial, so only another denial can replace it.
func readLogin(tx state.Tx, id string) (*apppb.PlanLogin, bool) {
	b, ok, err := tx.Get(sharePrivate, planLoginKey+id)
	if err != nil || !ok {
		return nil, err == nil
	}
	row := &apppb.PlanLogin{}
	if proto.Unmarshal(b, row) != nil || row.ObservedAtMs <= 0 {
		return nil, false
	}
	switch row.Status {
	case apppb.PlanLogin_valid, apppb.PlanLogin_unknown, apppb.PlanLogin_expired, apppb.PlanLogin_revoked:
		return row, true
	}
	return nil, false
}

func recordLogin(tx state.Tx, agent string, p *Provider, version string, started int64, status apppb.PlanLogin_Status) error {
	id, _, err := currentPlanID(tx, agent, p, version)
	if err != nil || id == "" {
		return err
	}
	if status == apppb.PlanLogin_valid || status == apppb.PlanLogin_unknown {
		previous, readable := readLogin(tx, id)
		if !readable {
			return nil
		}
		// A concurrent turn may have made its last call before a denial.
		if status == apppb.PlanLogin_valid && started <= previous.GetObservedAtMs() {
			return nil
		}
		// An unrelated failure cannot clear an explicit OAuth denial.
		if status == apppb.PlanLogin_unknown && (previous.GetStatus() == apppb.PlanLogin_expired || previous.GetStatus() == apppb.PlanLogin_revoked) {
			return nil
		}
	}
	return putMessage(tx, sharePrivate, planLoginKey+id, &apppb.PlanLogin{Status: status, ObservedAtMs: time.Now().UnixMilli()})
}

func planLogin(tx state.Tx, id string, now time.Time) apppb.PlanLogin_Status {
	row, _ := readLogin(tx, id)
	switch row.GetStatus() {
	case apppb.PlanLogin_expired, apppb.PlanLogin_revoked:
		return row.Status
	case apppb.PlanLogin_valid:
		if age := now.Sub(time.UnixMilli(row.ObservedAtMs)); age >= 0 && age < 10*time.Minute {
			return row.Status
		}
	}
	return apppb.PlanLogin_unknown
}
