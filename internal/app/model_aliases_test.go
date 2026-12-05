package app

import (
	"maps"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// What was saved under an agent's alias before its models were listed by
// id names the model's id once the list comes, on its own sign-in or one
// of its accounts; another provider's is left as it is, its ids being its
// own, and correcting again changes nothing.
func TestSavedAliasesAreCorrectedOnceTheModelsAreListed(t *testing.T) {
	f := newFixture(t)
	const (
		own      = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
		provided = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
		provider = "cccccccccccccccccccccccccc"
		account  = "dddddddddddddddddddddddddd"
		onAcct   = "eeeeeeeeeeeeeeeeeeeeeeeeee"
		project  = "/synthetic/project"
	)
	byAlias := &apppb.ChildDefaults{ChangedMs: 1, Agents: []*apppb.AgentDefault{{Agent: "gate", Model: &apppb.DefaultModel{Model: "opus"}}}}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		for _, s := range []*apppb.Session{
			{Id: own, Agent: "gate", Model: "opus", CustomModel: true},
			{Id: provided, Agent: "gate", Provider: provider, Model: "opus", CustomModel: true},
			{Id: onAcct, Agent: "gate", Provider: account, Model: "opus", CustomModel: true},
		} {
			if err := saveSession(tx, s); err != nil {
				return err
			}
		}
		if err := putMessage(tx, providers, account, &apppb.Provider{Id: account, Name: "synthetic", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT}); err != nil {
			return err
		}
		if err := putMessage(tx, childDefaults, childDefaultsID, byAlias); err != nil {
			return err
		}
		return putMessage(tx, projectDefaults, project, byAlias)
	}); err != nil {
		t.Fatal(err)
	}
	list := []*apppb.Model{{Name: "Default"}, {Id: "claude-opus-5-5", Aliases: []string{"opus"}}}
	if err := f.app.correctAliases(f.ctx, "gate", list); err != nil {
		t.Fatal(err)
	}
	if s := f.session(own); s.GetModel() != "claude-opus-5-5" || s.GetCustomModel() {
		t.Fatalf("own sign-in: %q, custom %v", s.GetModel(), s.GetCustomModel())
	}
	if s := f.session(onAcct); s.GetModel() != "claude-opus-5-5" || s.GetCustomModel() {
		t.Fatalf("on an account: %q, custom %v", s.GetModel(), s.GetCustomModel())
	}
	if s := f.session(provided); s.GetModel() != "opus" || !s.GetCustomModel() {
		t.Fatalf("on a provider: %q, custom %v", s.GetModel(), s.GetCustomModel())
	}
	defaults := func(collection, id string) *apppb.ChildDefaults {
		d := &apppb.ChildDefaults{}
		if err := proto.Unmarshal(f.rows(collection)[id], d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	network := defaults(childDefaults, childDefaultsID)
	if got := network.GetAgents()[0].GetModel().GetModel(); got != "claude-opus-5-5" || network.GetChangedMs() <= 1 {
		t.Fatalf("Network default %q changed at %d", got, network.GetChangedMs())
	}
	if got := defaults(projectDefaults, project).GetAgents()[0].GetModel().GetModel(); got != "claude-opus-5-5" {
		t.Fatalf("project default %q", got)
	}

	// Nothing it corrected is written again. Sessions on providers are
	// left out: the Node's own reactions to them may write them meanwhile.
	versions := func() map[string]uint64 {
		out := map[string]uint64{}
		for _, c := range []string{sessions, childDefaults, projectDefaults} {
			page, err := f.srv.Read(f.ctx, c, 0, 1000, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range page.Rows {
				if c != sessions || r.ID == own {
					out[c+"/"+r.ID] = r.Version
				}
			}
		}
		return out
	}
	before := versions()
	if err := f.app.correctAliases(f.ctx, "gate", list); err != nil {
		t.Fatal(err)
	}
	if after := versions(); !maps.Equal(before, after) {
		t.Fatalf("written again: %v, then %v", before, after)
	}
}
