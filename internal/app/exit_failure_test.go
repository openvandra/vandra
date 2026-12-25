package app

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Bowl42/modelwire/dialect/anthropic"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/openvandra/vandra/internal/app/internal/bridgewire"
)

// A lender's model refusing a prompt too long reaches the borrower's
// agent as the 400 Claude Code compacts on, with its numbers, whether or
// not older hosts would have forwarded the original error.
func TestExitFailureReachesTheBorrowersAgentAsItsAPIWouldSayIt(t *testing.T) {
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.stop()
	p := addRouterExit(t, f, asking)
	for _, c := range []struct {
		hide   bool
		ask    string
		status int
		says   string
	}{
		{false, "too long", 400, "prompt is too long: 227000 tokens > 200000 maximum"},
		// A sign-in failure stays private with both settings.
		{false, "fail raw", 500, "the Exit engine could not sign in"},
		{true, "too long", 400, "prompt is too long: 227000 tokens > 200000 maximum"},
		{true, "fail raw", 500, "the Exit engine could not answer this turn"},
	} {
		f.host.current.Load().SetHideEngineErrors(c.hide)
		var got exitAnswer
		if err := asking.app.answerBridge(asking.ctx, p, "", exitTurn(c.ask), got.send); err != nil {
			t.Fatal(err)
		}
		if len(got.events) != 1 || got.events[0].GetError() == nil {
			t.Fatalf("%s: events %v", c.ask, got.events)
		}
		rec := httptest.NewRecorder()
		w, err := bridgewire.NewWriter(anthropic.Messages, rec, &neutral.Request{Model: "opus", Stream: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Send(got.events[0]); err != nil {
			t.Fatal(err)
		}
		body := rec.Body.String()
		_, readErr := anthropic.Messages.ReadResponse(rec.Result())
		read, ok := readErr.(*neutral.Error)
		if rec.Code != c.status || !ok || read.Message != c.says || strings.Contains(body+got.events[0].String(), lenderSecret) {
			t.Errorf("hide %v, %s: status %d, %s; event %v", c.hide, c.ask, rec.Code, body, got.events[0])
		}
	}
}
