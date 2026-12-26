package app

import (
	"context"
	"crypto/ed25519"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
)

// ShareTokens is implemented by the Node's keywire Network.
type ShareTokens interface {
	SignInvite([16]byte, ed25519.PublicKey, []byte, time.Time) ([]byte, error)
	SignShare([16]byte, keywire.Grantee, []byte, time.Time) ([]byte, error)
	CloseGuests([16]byte)
}

var (
	_ state.RowView   = (*App)(nil)
	_ state.LogSource = (*App)(nil)
	_ state.LogSource = (*transcripts)(nil)
	_ wholeSource     = (*App)(nil)
	_ wholeSource     = guestBlobs{}
	_ wholeSink       = shareWrites{}
	_ ShareTokens     = (*keywire.Network)(nil)
)

// ShareNetwork supplies the owner-signed name and the Node's current reach.
type ShareNetwork interface {
	NetworkName() string
	ShareReach() ShareReach
}

type ShareReach struct {
	Network           keywire.NetworkID
	NodeKey           keywire.Key
	Endpoints, Relays []string
}

// guestAllowedCommand says whether the catalogue admits guests to the
// method name.
func guestAllowedCommand(name string) bool {
	m, ok := api.Node.Method(name)
	return ok && m.Callers.Has(api.ByGuest)
}

func (a *App) registerSharing(r *catalogued) {
	for _, name := range []string{"share.invite", "share.revoke", "share.join", "share.leave"} {
		r.Handle(name, resultCommand(shareQuery{a, name}.Query))
	}
	// The guests' view of the share/ prefix collections is declared in
	// Collections; its logs, blobs and blob writes are served here, for
	// guests alone (the sources read each peer's own view).
	r.HandleLogs("share/", a)
	r.HandleBlobs("share/", wholeBlobs{guestBlobs{a}})
	r.HandleBlobWrites("share/", wholeWrites{shareWrites{a}})
}

// answerRequest answers a device's request from a device, and a guest's
// from a guest; the two carry the same command name.
func (a *App) answerRequest(ctx context.Context, c state.Call) error {
	if c.Peer.Role == keywire.RoleGuest {
		return a.guestCommand("request.answer")(ctx, c)
	}
	return a.answerDeviceRequest(ctx, c)
}

func device(peer keywire.Peer) bool {
	return peer.Role == keywire.RoleMember
}

func busy() error {
	return &state.Rejection{Code: "busy", Message: "the share authority is full; try again"}
}

func forbidden() error {
	return &state.Rejection{Code: "forbidden", Message: "this share does not permit this request"}
}

func (a *App) shareLoop(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		_ = a.expireShares(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
