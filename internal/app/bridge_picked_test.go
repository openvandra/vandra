package app

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// A bridged request asks for the model by the long-context name picked
// for its session, which Claude Code sends without the suffix; any other
// model it names is left as it is unless the bridge's listing offers only
// that "[1m]" name resolving to the model asked.
func TestABridgedRequestAsksByTheNamePicked(t *testing.T) {
	f := newFixture(t)
	create(f)
	pick := func(model string) {
		t.Helper()
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			s, err := loadSession(tx, sid)
			if err != nil {
				return err
			}
			s.Model = model
			return saveSession(tx, s)
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ picked, asked, want string }{
		{"synthetic-large[1m]", "synthetic-large", "synthetic-large[1m]"},
		{"synthetic-large[1m]", "synthetic-small", "synthetic-small"},
		{"synthetic-large", "synthetic-large", "synthetic-large"},
		{"[1m]", "", ""},
		{"", "synthetic-large", "synthetic-large"},
	} {
		pick(c.picked)
		if got := f.app.pickedName(f.ctx, nil, sid, c.asked); got != c.want {
			t.Errorf("picked %q, asked %q: got %q, want %q", c.picked, c.asked, got, c.want)
		}
	}
	if got := f.app.pickedName(f.ctx, nil, "missingaaaaaaaaaaaaaaaaaaa", "synthetic-large"); got != "synthetic-large" {
		t.Errorf("no session: got %q", got)
	}

	offered := []*apppb.Model{
		{Id: "synthetic-long[1m]", Resolved: "synthetic-long"},
		{Id: "synthetic-both[1m]", Resolved: "synthetic-both"},
		{Id: "synthetic-both", Resolved: "synthetic-both"},
		{Id: "large[1m]", Resolved: "synthetic-large-2[1m]"},
		{Id: "small", Resolved: "synthetic-small-1"},
	}
	for _, c := range []struct{ asked, want string }{
		{"synthetic-long", "synthetic-long[1m]"},
		{"synthetic-both", "synthetic-both"},
		{"large", "large"},
		{"synthetic-small-1", "synthetic-small-1"},
		{"unknown", "unknown"},
	} {
		if got := offeredLongContext(offered, c.asked); got != c.want {
			t.Errorf("offered asked %q: got %q, want %q", c.asked, got, c.want)
		}
	}
}

// An external bridge caller (outside any Vandra session) asking for a
// natively 1M model without its "[1m]" suffix or beta reaches the Exit
// under the listed "[1m]" name, while unlisted aliases and resolved ids
// remain refused.
func TestExternalBridgeResolvesNativeLongContextModel(t *testing.T) {
	lender := exitHost(t)
	lender.app.mu.Lock()
	lender.app.models["gate"] = []*apppb.Model{
		{Id: "synthetic-long[1m]", Resolved: "synthetic-long"},
		{Id: "large[1m]", Resolved: "synthetic-large-2[1m]"},
		{Id: "small", Resolved: "synthetic-small-1"},
	}
	lender.app.mu.Unlock()
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, lender, asking)
	if asking.app.cachedExitEngines(asking.ctx, p.ExitId) == nil {
		t.Fatal("no offer")
	}
	key, err := os.ReadFile(asking.app.keyFile(p))
	if err != nil {
		t.Fatal(err)
	}
	asking.waitBridges()
	base, err := asking.app.bridgeBase(p.Id, "anthropic.messages")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		model  string
		status int
	}{
		{"synthetic-long", http.StatusOK},
		{"synthetic-long[1m]", http.StatusOK},
		{"small", http.StatusOK},
		{"large", http.StatusNotFound},
		{"synthetic-small-1", http.StatusNotFound},
	} {
		body := `{"model":"` + c.model + `","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
		req, err := http.NewRequest(http.MethodPost, base+"/v1/messages", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("x-api-key", string(key))
		req.Header.Set("anthropic-version", "2023-06-01")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		gotBody, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != c.status {
			t.Errorf("model %q: status %d, want %d: %s", c.model, resp.StatusCode, c.status, gotBody)
		}
	}
}
