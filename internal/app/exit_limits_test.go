package app

import (
	"bytes"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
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
	private := syntheticWindow("key@private.invalid", "gate")
	private.Label, private.Group = "label@private.invalid", "group@private.invalid"
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := putMessage(tx, limits, "home:gate", &apppb.ProviderLimits{Provider: "home:gate", Windows: []*apppb.LimitWindow{private, syntheticWindow("week", "caller")}}); err != nil {
			return err
		}
		return observeLimits(tx, "caller", nil, "", []*apppb.LimitWindow{syntheticWindow("five", "caller")})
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
	if bytes.Contains(b, []byte("private.invalid")) || !listed.ReportsLimits {
		t.Fatal("private metadata or missing capability")
	}
	// Decode the actual reply as a borrower predating both limits fields.
	file := protodesc.ToFileDescriptorProto(apppb.File_vandra_app_v1_bridge_proto)
	for _, m := range file.MessageType {
		if m.GetName() == "Engines" {
			m.Field = m.Field[:1]
		}
	}
	old, err := protodesc.NewFile(file, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	desc := old.Messages().ByName("Engines")
	legacy := dynamicpb.NewMessage(desc)
	if err := (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(b, legacy); err != nil || legacy.Get(desc.Fields().ByName("engines")).List().Len() != 1 {
		t.Fatalf("legacy listing: %v %v", legacy, err)
	}
	got := listed.GetLimits()
	if len(got) != 1 || got[0].Provider != "home:gate" || len(got[0].Windows) != 1 || got[0].Windows[0].Agent != "gate" {
		t.Fatalf("lent limits: %v", got)
	}
}

func TestExitOpaqueWindowKeysSurviveReordering(t *testing.T) {
	host := exitHost(t)
	kp, share, _ := host.redeem(t)
	cl := host.client(t, kp, share)
	read := func(first, second string) []*apppb.LimitWindow {
		t.Helper()
		limitsMust(t, host.srv.Update(host.ctx, func(tx state.Tx) error {
			return observeLimits(tx, "gate", nil, "", []*apppb.LimitWindow{syntheticWindow(first, "gate"), syntheticWindow(second, "gate")})
		}))
		b, err := cl.Query(host.ctx, enginesQuery, nil)
		limitsMust(t, err)
		var out apppb.Engines
		limitsMust(t, proto.Unmarshal(b, &out))
		return out.Limits[0].Windows
	}
	const a, b = "codex_spark:primary", "codex_spark:secondary"
	x, y := read(a, b), read(b, a)
	if x[0].Id == a || x[0].Id == x[1].Id || x[0].Id != y[1].Id || x[1].Id != y[0].Id {
		t.Fatalf("unstable keys: %v %v", x, y)
	}
}
