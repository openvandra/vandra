package app

import (
	"encoding/hex"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

// A lender that sets a lent grant to have no end keeps its borrower,
// whose Network renews its share in place and says it does not expire;
// revoking it still ends it.
func TestExitGrantSetToNoExpiryIsRenewedInPlace(t *testing.T) {
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.stop()
	p := addRouterExit(t, f, asking)
	host := f.host.current.Load()
	grants := host.Grants()
	if len(grants) != 1 {
		t.Fatalf("grants: %v", grants)
	}
	id := hex.EncodeToString(grants[0].Id)
	if err := host.SetExpiry(id, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := asking.app.refreshExitEngines(asking.ctx, p.ExitId); err != nil {
		t.Fatal(err)
	}
	var e *apppb.Exit
	if err := asking.srv.Update(asking.ctx, func(tx state.Tx) (err error) { e, err = loadExit(tx, p.ExitId); return err }); err != nil {
		t.Fatal(err)
	}
	token, err := keywire.VerifyToken(e.Share, keywire.NetworkID(e.Host.Network), time.Now(), Domain)
	if err != nil || !token.Expires.IsZero() {
		t.Fatalf("renewed share ends %v: %v", token.Expires, err)
	}
	b, err := asking.app.exitStatuses(asking.ctx)
	if err != nil {
		t.Fatal(err)
	}
	statuses := &apppb.ExitStatuses{}
	if err := proto.Unmarshal(b, statuses); err != nil || len(statuses.Exits) != 1 || statuses.Exits[0].ExpiresMs != exit.NoExpiry {
		t.Fatalf("status: %v %v", statuses, err)
	}
	if err := host.Revoke(id); err != nil {
		t.Fatal(err)
	}
	if err := asking.app.refreshExitEngines(asking.ctx, p.ExitId); err == nil {
		t.Fatal("a revoked grant with no expiry still answered")
	}
}
