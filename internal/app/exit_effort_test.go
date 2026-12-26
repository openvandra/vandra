package app

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestExitEffortIsValidatedSavedAndReachesTheEngine(t *testing.T) {
	lender := exitHost(t)
	lender.app.mu.Lock()
	lender.app.models["gate"] = []*apppb.Model{{Id: "claude-x", Efforts: []*apppb.Effort{{Id: "ultra"}}, DefaultEffort: "ultra"}}
	lender.app.mu.Unlock()
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, lender, asking)
	if asking.app.cachedExitEngines(asking.ctx, p.ExitId) == nil {
		t.Fatal("no offer")
	}
	asking.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(p.Id), Model: proto.String("claude-x"), Effort: proto.String("high")})
	asking.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(p.Id), Model: proto.String("claude-x"), Effort: proto.String("ultra")})
	if asking.session(sidA).GetEffort() != "ultra" {
		t.Fatal("effort was not saved")
	}
	key, err := asking.app.sessionBridgeKey(p, sidA)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	// Both fronts may supply a CLI default: the saved choice wins verbatim,
	// including empty, which lets the lender apply its default.
	asking.waitBridges()
	base, err := asking.app.bridgeBase(p.Id, "anthropic.messages")
	if err != nil {
		t.Fatal(err)
	}
	for _, effort := range []string{"ultra", ""} {
		asking.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(p.Id), Model: proto.String("claude-x"), Effort: proto.String(effort)})
		for _, front := range []struct{ path, body string }{
			{"/v1/messages", `{"model":"claude-x","max_tokens":10,"stream":true,"output_config":{"effort":"high"},"messages":[{"role":"user","content":"effort"}]}`},
			{"/v1/responses", `{"model":"claude-x","stream":true,"reasoning":{"effort":"minimal"},"input":[{"role":"user","content":"effort"}]}`},
		} {
			req, err := http.NewRequest(http.MethodPost, base+front.path, strings.NewReader(front.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("x-api-key", string(b))
			req.Header.Set("anthropic-version", "2023-06-01")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != 200 || !strings.Contains(string(body), "effort="+effort+";") {
				t.Fatalf("%s: %d %s", front.path, resp.StatusCode, body)
			}
		}
	}

	// A provider's bare ids must not inherit the own catalog's efforts.
	if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error {
		rec, err := loadExitOffer(tx, p.ExitId)
		if err != nil {
			return err
		}
		rec.Engines.Engines[0].Providers = []*apppb.EngineProvider{{Id: pid, Models: []string{"claude-x"}}}
		p.EngineProvider = pid
		if err := putMessage(tx, providers, p.Id, p); err != nil {
			return err
		}
		return putMessage(tx, exitOffers, p.ExitId, rec)
	}); err != nil {
		t.Fatal(err)
	}
	asking.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(p.Id), Model: proto.String("claude-x"), Effort: proto.String("ultra")})
}
