package app

import (
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type resumableGate struct{ modeledGate }

func (resumableGate) Resume() string { return "gate --resume {id}" }

func TestAgentsSayHowToGoOnInTheirOwnInterface(t *testing.T) {
	f := waitModels(t, newFixtureWith(t, func(g *gate) Agent { return resumableGate{modeledGate{g}} }))
	a := &apppb.Agent{}
	if err := proto.Unmarshal(f.rows(agents)["gate"], a); err != nil {
		t.Fatal(err)
	}
	if a.GetResume() != "gate --resume {id}" {
		t.Fatalf("resume %q", a.GetResume())
	}
}
