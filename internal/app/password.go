package app

import (
	"context"
	"errors"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	passwordName  = "password"
	passwordQuery = "admission.setPassword"
)

// ErrPassword says a password was not taken, and why.
var ErrPassword = errors.New("app: password not taken")

// Password is the Node's password, which clients see in the "password"
// collection and change with the "password.set" query.
type Password interface {
	// SetPassword sets it, or with "" takes it away, and tells whether the
	// Node has one now. A password it does not take is refused with an
	// error wrapping ErrPassword, and nothing changes.
	SetPassword(password string) (bool, error)
}

// SetPasswordInfo replaces the "password" collection's row.
func (a *App) SetPasswordInfo(ctx context.Context, enabled bool) error {
	return a.update(ctx, func(tx state.Tx) error {
		b, err := proto.Marshal(&apppb.Password{Enabled: enabled})
		if err != nil {
			return err
		}
		return tx.Put(passwordName, passwordName, b)
	})
}

// passwordSetter answers the "password.set" query.
type passwordSetter struct{ a *App }

func (h passwordSetter) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if err := h.a.networkSettingsAuthority(peer); err != nil {
		return nil, err
	}
	if !h.a.admissionMu.TryLock() {
		return nil, busy()
	}
	defer h.a.admissionMu.Unlock()
	var q apppb.SetPassword
	if err := proto.Unmarshal(args, &q); err != nil || len(q.GetPassword()) > keywire.MaxPairData {
		return nil, invalid("malformed password.set query")
	}
	if h.a.Password == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node takes no password"}
	}
	enabled, err := h.a.Password.SetPassword(q.GetPassword())
	if errors.Is(err, ErrPassword) {
		return nil, invalid(err.Error())
	}
	if err != nil {
		return nil, err
	}
	if err := h.a.SetPasswordInfo(ctx, enabled); err != nil {
		return nil, err
	}
	return proto.Marshal(&apppb.Password{Enabled: enabled})
}
