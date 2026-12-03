package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
	"google.golang.org/protobuf/proto"
)

const routersName = "routers"
const routerSettingsName = "router_settings"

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
func (a *App) saveRouter(tx state.Tx, peer keywire.Peer, m *apppb.SaveRouter) error {
	if !device(peer) {
		return &state.Rejection{Code: "forbidden", Message: "only Network devices choose routers"}
	}
	if err := cleanRouter(m.GetRouter()); err != nil {
		return err
	}
	if m.GetRouter() != "" && m.GetRouter() != "manual" && a.Routers[m.GetRouter()] == nil {
		return invalid("router unavailable on this Node")
	}
	held, err := loadRouterSettings(tx)
	if err != nil {
		return err
	}
	d := &apppb.RouterSettings{Router: m.GetRouter(), ChangedMs: max(time.Now().UnixMilli(), held.GetChangedMs()+1)}
	signal(a.routerChanged)
	return putMessage(tx, routerSettingsName, "network", d)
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
func (a *App) setRouter(tx state.Tx, peer keywire.Peer, m *apppb.SetRouter) error {
	if !device(peer) {
		return &state.Rejection{Code: "forbidden", Message: "only Network devices choose routers"}
	}
	if err := cleanRouter(m.GetRouter()); err != nil {
		return err
	}
	if m.GetRouter() != "" && m.GetRouter() != "manual" && a.Routers[m.GetRouter()] == nil {
		return invalid("router unavailable on this Node")
	}
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	s.Router = m.GetRouter()
	return saveSession(tx, s)
}
func (a *App) publishRouters(ctx context.Context) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		for id, p := range a.Routers {
			info := p.Info()
			if err := putMessage(tx, routersName, id, &apppb.RouterInfo{Id: id, Name: info.Name, Capabilities: info.Capabilities}); err != nil {
				return err
			}
		}
		return nil
	})
}
