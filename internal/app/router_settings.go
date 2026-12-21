package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
	"google.golang.org/protobuf/proto"
)

const routersName = "routers"
const routerSettingsName = "router-settings"

func cleanRouter(id string) error {
	if id != "" && !router.ValidID(id) {
		return invalid("invalid router id")
	}
	return nil
}
func loadRouterSettings(tx state.Tx) (*apppb.RouterSettings, error) {
	d := &apppb.RouterSettings{}
	b, ok, err := tx.Get(routerSettingsName, "network")
	if err != nil || !ok {
		return d, err
	}
	return d, proto.Unmarshal(b, d)
}
func (a *App) saveRouter(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m, err := decodePlugin[apppb.SaveRouter](args)
	if err != nil {
		return nil, err
	}
	if err := cleanRouter(m.GetRouter()); err != nil {
		return nil, err
	}
	if err := a.checkRouterDefault(ctx, m.GetRouter()); err != nil {
		return nil, err
	}
	return nil, a.srv.Update(ctx, func(tx state.Tx) error {
		held, err := loadRouterSettings(tx)
		if err != nil {
			return err
		}
		d := &apppb.RouterSettings{Router: m.GetRouter(), ChangedMs: max(time.Now().UnixMilli(), held.GetChangedMs()+1)}
		signal(a.routerChanged)
		return putMessage(tx, routerSettingsName, "network", d)
	})
}
func takeRouterSettings(tx state.Tx, d *apppb.RouterSettings) (bool, error) {
	held, err := loadRouterSettings(tx)
	if err != nil {
		return false, err
	}
	x, _ := proto.Marshal(d)
	y, _ := proto.Marshal(held)
	hx, hy := sha256.Sum256(x), sha256.Sum256(y)
	if d.GetChangedMs() < held.GetChangedMs() || d.GetChangedMs() == held.GetChangedMs() && bytes.Compare(hx[:], hy[:]) <= 0 {
		return false, nil
	}
	return true, putMessage(tx, routerSettingsName, "network", d)
}
