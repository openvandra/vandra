package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/router"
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
	p, err := a.pluginsLoaded()
	if err != nil {
		return nil, err
	}
	cur, rev, err := a.loadRouterDefault(ctx, p.reg)
	if err != nil {
		return nil, err
	}
	if err := a.checkRouterDefault(ctx, m); err != nil {
		return nil, err
	}
	var d *apppb.RouterSettings
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		held, err := loadRouterSettings(tx)
		if err != nil {
			return err
		}
		if len(held.Nodes) > 0 && len(m.Nodes) == 0 && !m.Confirm {
			return invalid("confirm replacing all per-Node router bindings")
		}
		d = &apppb.RouterSettings{Router: m.Router, Nodes: m.Nodes, ExplicitDefault: true, ChangedMs: max(time.Now().UnixMilli(), held.ChangedMs+1, cur.ChangedMs+1)}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := a.commitRouter(ctx, p, rev, d); err != nil {
		return nil, pluginError(err)
	}
	signal(a.routerChanged)
	return nil, nil
}

func routerHash(d *apppb.RouterSettings) string {
	b, _ := deterministic.Marshal(d)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func newerRouter(d *apppb.RouterSettings, ms int64, hash string) bool {
	return d.ChangedMs > ms || d.ChangedMs == ms && routerHash(d) > hash
}

func takeRouterSettings(tx state.Tx, d *apppb.RouterSettings) (bool, error) {
	held, err := loadRouterSettings(tx)
	if err != nil {
		return false, err
	}
	if !newerRouter(d, held.ChangedMs, routerHash(held)) {
		return false, nil
	}
	return true, putMessage(tx, routerSettingsName, "network", d)
}
