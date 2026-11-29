package fakeagent

import (
	"context"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type accountOutput struct {
	liveFunc
	account *apppb.AgentAccount
}

func (o *accountOutput) Account(account *apppb.AgentAccount, _ *apppb.AgentRestrictions) error {
	o.account = account
	return nil
}

func TestAccountIsOfferedAndReported(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	account, _, err := a.Account(context.Background())
	if err != nil || account.GetLabel() != "Test plan" || account.GetEmail() != "gardener@example.invalid" {
		t.Fatalf("account %v, error %v", account, err)
	}
	out := &accountOutput{liveFunc: func(l app.Live) error { return nil }}
	if err := a.Turn(context.Background(), session, app.Prompt{Text: "hello"}, out); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(account, out.account) {
		t.Fatalf("reported account %v", out.account)
	}
}
