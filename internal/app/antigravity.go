package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const antigravity = "antigravity"
const antigravityID = "network"

func cleanAntigravity(d *apppb.Antigravity) error {
	if d.GetChangedMs() < 0 {
		return invalid("malformed time")
	}
	return nil
}

func loadAntigravity(tx state.Tx) (*apppb.Antigravity, error) {
	d := &apppb.Antigravity{}
	b, _, err := tx.Get(antigravity, antigravityID)
	if err != nil {
		return nil, err
	}
	return d, proto.Unmarshal(b, d)
}

func (a *App) saveAntigravity(tx state.Tx, peer keywire.Peer, m *apppb.SaveAntigravity) error {
	if !device(peer) {
		return &state.Rejection{Code: "forbidden", Message: "only the Network's devices set Antigravity mode"}
	}
	held, err := loadAntigravity(tx)
	if err != nil {
		return err
	}
	next := &apppb.Antigravity{Acp: m.GetAcp(), ChangedMs: max(time.Now().UnixMilli(), held.GetChangedMs()+1)}
	signal(a.antigravityChanged)
	return putMessage(tx, antigravity, antigravityID, next)
}

func takeAntigravity(tx state.Tx, theirs *apppb.Antigravity) (bool, error) {
	held, err := loadAntigravity(tx)
	if err != nil || !antigravityNewer(theirs, held) {
		return false, err
	}
	return true, putMessage(tx, antigravity, antigravityID, theirs)
}

func antigravityNewer(x, y *apppb.Antigravity) bool {
	if x.GetChangedMs() != y.GetChangedMs() {
		return x.GetChangedMs() > y.GetChangedMs()
	}
	xb, _ := proto.MarshalOptions{Deterministic: true}.Marshal(x)
	yb, _ := proto.MarshalOptions{Deterministic: true}.Marshal(y)
	xs, ys := sha256.Sum256(xb), sha256.Sum256(yb)
	return bytes.Compare(xs[:], ys[:]) > 0
}

// usesACP is the mode d sets: ACP until a person chooses one.
func usesACP(d *apppb.Antigravity) bool {
	return d.GetChangedMs() == 0 || d.GetAcp()
}

func antigravityOff(id string, acp bool) bool {
	return id == "agy" && acp || id == "agy-acp" && !acp
}

func (a *App) antigravityUpdated(ctx context.Context) {
	_ = a.publishAgents(ctx)
	if a.mgr != nil {
		a.mgr.wake()
	}
}
