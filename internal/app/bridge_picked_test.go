package app

import (
	"testing"

	"github.com/Bowl42/keywire/go/state"
)

// A bridged request asks for the model by the long-context name picked
// for its session, which Claude Code sends without the suffix; any other
// model it names is left as it is.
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
		if got := f.app.pickedName(f.ctx, sid, c.asked); got != c.want {
			t.Errorf("picked %q, asked %q: got %q, want %q", c.picked, c.asked, got, c.want)
		}
	}
	if got := f.app.pickedName(f.ctx, "missingaaaaaaaaaaaaaaaaaaa", "synthetic-large"); got != "synthetic-large" {
		t.Errorf("no session: got %q", got)
	}
}
