package app

import (
	"context"
	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const admissionName = "admission"

type AdmissionInfo struct {
	ID, Name       string
	Enabled        bool
	Schema, Values []byte
	Secrets        map[string]bool
}
type Admission interface {
	ConfigureAdmission(context.Context, string, bool, []byte, map[string]string) (AdmissionInfo, error)
}

func (a *App) SetAdmissionInfo(ctx context.Context, info AdmissionInfo) error {
	b, err := proto.Marshal(admissionMessage(info))
	if err != nil {
		return err
	}
	return a.srv.Update(ctx, func(tx state.Tx) error { return tx.Put(admissionName, info.ID, b) })
}
func admissionMessage(i AdmissionInfo) *apppb.AdmissionSettings {
	return &apppb.AdmissionSettings{Id: i.ID, Name: i.Name, Enabled: i.Enabled, SchemaJson: i.Schema, ValuesJson: i.Values, Secrets: i.Secrets}
}

type admissionSetter struct{ a *App }

func (h admissionSetter) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if err := h.a.admissionAuthority(peer); err != nil {
		return nil, err
	}
	if !h.a.admissionMu.TryLock() {
		return nil, busy()
	}
	defer h.a.admissionMu.Unlock()
	var q apppb.ConfigureAdmission
	if len(args) > 8192 || proto.Unmarshal(args, &q) != nil {
		return nil, invalid("malformed admission configuration")
	}
	if h.a.Admission == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "admission unavailable"}
	}
	i, err := h.a.Admission.ConfigureAdmission(ctx, q.GetId(), q.GetEnabled(), q.GetValuesJson(), q.GetSecrets())
	if err != nil {
		return nil, invalid(err.Error())
	}
	if err = h.a.SetAdmissionInfo(ctx, i); err != nil {
		return nil, err
	}
	return proto.Marshal(admissionMessage(i))
}

// Both password and plugin settings change who can join this Network.
func (a *App) admissionAuthority(peer keywire.Peer) error {
	if !device(peer) {
		return forbidden()
	}
	if a.Devices != nil {
		member, temporary := a.Devices.Standing(peer.Key.String())
		if !member || temporary {
			return forbidden()
		}
	}
	return nil
}
