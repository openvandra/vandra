package app

import (
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func syntheticWindow(id, agent string) *apppb.LimitWindow {
	used := 0.25
	return &apppb.LimitWindow{Id: id, Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, Label: "5h", UsedFraction: &used, Agent: agent, ObservedAtMs: time.Now().UnixMilli()}
}

// An Exit lends only what its grant names, and of its plans only those:
// another agent's limits stay with it, even when kept next to the lent
// one's.
func TestExitListsOnlyTheLentAgentsLimits(t *testing.T) {
	f := exitHost(t)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := putMessage(tx, limits, "home:gate", &apppb.ProviderLimits{Provider: "home:gate", Windows: []*apppb.LimitWindow{syntheticWindow("five", "gate"), syntheticWindow("week", "caller")}}); err != nil {
			return err
		}
		return observeLimits(tx, "caller", nil, []*apppb.LimitWindow{syntheticWindow("five", "caller")})
	}); err != nil {
		t.Fatal(err)
	}
	kp, share, _ := f.redeem(t)
	b, err := f.client(t, kp, share).Query(f.ctx, enginesQuery, nil)
	if err != nil {
		t.Fatal(err)
	}
	listed := &apppb.Engines{}
	if err := proto.Unmarshal(b, listed); err != nil {
		t.Fatal(err)
	}
	got := listed.GetLimits()
	if len(got) != 1 || got[0].Provider != "home:gate" || len(got[0].Windows) != 1 || got[0].Windows[0].Agent != "gate" {
		t.Fatalf("lent limits: %v", got)
	}
}
