package app

import (
	"bytes"
	"context"
	"errors"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const admissionName = "admission"

type AdmissionInfo struct {
	ID, Name       string
	Enabled        bool
	Active         bool
	Schema, Values []byte
	Secrets        map[string]bool
}
type Admission interface {
	ConfigureAdmission(context.Context, string, bool, []byte, map[string]string) (AdmissionInfo, error)
	AdmissionInfos() []AdmissionInfo
}

func (a *App) SetAdmissionInfo(ctx context.Context, info AdmissionInfo) error {
	b, err := proto.Marshal(admissionMessage(info))
	if err != nil {
		return err
	}
	return a.update(ctx, func(tx state.Tx) error {
		old, ok, err := tx.Get(admissionName, info.ID)
		if err != nil {
			return err
		}
		if ok && bytes.Equal(old, b) {
			return nil
		}
		return tx.Put(admissionName, info.ID, b)
	})
}
func admissionMessage(i AdmissionInfo) *apppb.AdmissionSettings {
	return &apppb.AdmissionSettings{Id: i.ID, Name: i.Name, Enabled: i.Enabled, Active: i.Active, SchemaJson: i.Schema, ValuesJson: i.Values, Secrets: i.Secrets}
}

type admissionSetter struct{ a *App }

func (h admissionSetter) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if err := h.a.networkSettingsAuthority(peer); err != nil {
		return nil, err
	}
	if !h.a.admissionMu.TryLock() {
		return nil, errors.New("admission settings busy")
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
	if i.ID != "" {
		if publishErr := h.a.SetAdmissionInfo(ctx, i); publishErr != nil {
			return nil, publishErr
		}
	}
	if err != nil {
		return nil, err
	}
	return proto.Marshal(admissionMessage(i))
}

// Network-wide behavior settings require a permanent member device.
func (a *App) networkSettingsAuthority(peer keywire.Peer) error {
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

// RefreshAdmission publishes process health without racing a settings mutation.
func (a *App) RefreshAdmission(ctx context.Context) error {
	if !a.admissionMu.TryLock() {
		return nil
	}
	defer a.admissionMu.Unlock()
	for _, info := range a.Admission.AdmissionInfos() {
		if err := a.SetAdmissionInfo(ctx, info); err != nil {
			return err
		}
	}
	return nil
}

type admissionView struct{ a *App }

func (v admissionView) ViewRows(ctx context.Context, peer keywire.Peer, name string, after uint64, limit, maxBytes int) (state.Page, error) {
	if err := v.a.networkSettingsAuthority(peer); err != nil {
		return state.Page{}, err
	}
	return v.a.srv.Read(ctx, name, after, limit, maxBytes)
}
