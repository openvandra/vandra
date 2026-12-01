package agentplugin

import (
	"context"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// restrictedAgent's account permits a person's turns alone, as it says
// when asked and in its turns.
type restrictedAgent struct{ testAgent }

var personOnly = &apppb.AgentRestrictions{Restricted: true, Allowed: []apppb.AgentUse{apppb.AgentUse_AGENT_USE_PERSON}, Reason: "personal account"}

func (restrictedAgent) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	return &apppb.AgentAccount{Label: "Personal"}, personOnly, nil
}

func (restrictedAgent) Turn(_ context.Context, _ app.SessionRef, _ app.Prompt, out app.Output) error {
	return out.Account(&apppb.AgentAccount{Label: "Personal"}, personOnly)
}

type accountOut struct {
	app.Output
	account      *apppb.AgentAccount
	restrictions *apppb.AgentRestrictions
}

func (o *accountOut) Account(a *apppb.AgentAccount, r *apppb.AgentRestrictions) error {
	o.account, o.restrictions = a, r
	return nil
}

func TestAnAccountCarriesItsRestrictionsThroughThePlugin(t *testing.T) {
	p := startAs(t, "restricted")
	account, restrictions, err := p.Account(t.Context())
	if err != nil || account.GetLabel() != "Personal" || !proto.Equal(restrictions, personOnly) {
		t.Fatalf("answered %v, %v, %v", account, restrictions, err)
	}
	out := &accountOut{}
	if err := p.Turn(t.Context(), app.SessionRef{ID: "s1"}, app.Prompt{Text: "hi"}, out); err != nil {
		t.Fatal(err)
	}
	if out.account.GetLabel() != "Personal" || !proto.Equal(out.restrictions, personOnly) {
		t.Fatalf("reported %v, %v", out.account, out.restrictions)
	}
	// One unrestricted says nothing of restrictions.
	if _, restrictions, _ := start(t).Account(t.Context()); restrictions != nil {
		t.Fatalf("restrictions %v", restrictions)
	}
}

func (*accountOut) Submitted() {}
