package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/admission"
	"github.com/openvandra/vandra/internal/app"
)

type admissionStored struct {
	Enabled bool           `json:"enabled"`
	Values  map[string]any `json:"values"`
}
type admissionSettings struct {
	mu      sync.Mutex
	dir     string
	plugins map[string]*admission.Plugin
	stored  map[string]admissionStored
	status  map[string]map[string]bool
	ready   map[string]bool
	persist func(string, string) error
}

func loadAdmissionSettings(dir string) (*admissionSettings, error) {
	a := &admissionSettings{dir: dir, plugins: map[string]*admission.Plugin{}, stored: map[string]admissionStored{}, status: map[string]map[string]bool{}, ready: map[string]bool{}, persist: os.Rename}
	f, err := os.Open(filepath.Join(dir, "admission.json"))
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 100001))
	if err != nil || len(b) > 100000 || json.Unmarshal(b, &a.stored) != nil || a.stored == nil || len(a.stored) > 16 {
		return nil, errors.New("node: invalid admission settings")
	}
	return a, nil
}
func (a *admissionSettings) enabled(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stored[id].Enabled && a.ready[id]
}
func (a *admissionSettings) oidcOrigin() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	settings := a.stored["oidc"]
	if !settings.Enabled || !a.ready["oidc"] {
		return ""
	}
	origin, _ := settings.Values["origin"].(string)
	return origin
}
func (a *admissionSettings) info(id string) app.AdmissionInfo {
	p := a.plugins[id]
	s := a.stored[id]
	b, _ := json.Marshal(s.Values)
	identity := p.Identity()
	return app.AdmissionInfo{ID: id, Name: identity.Name, Enabled: s.Enabled, Active: s.Enabled && a.ready[id] && p.ConfigurationActive(), Schema: identity.Config, Values: b, Secrets: a.status[id]}
}
func (a *admissionSettings) add(ctx context.Context, p *admission.Plugin) error {
	p.ManageConfiguration()
	a.plugins[p.ID()] = p
	s, ok := a.stored[p.ID()]
	if !ok {
		a.stored[p.ID()] = admissionStored{Values: map[string]any{}}
		return nil
	}
	result, err := p.Configure(ctx, admission.Configuration{Values: s.Values})
	if err != nil {
		schema, _ := admission.DecodeSchema(p.Identity().Config)
		if schema.Validate(admission.Configuration{Values: s.Values}) != nil {
			s.Values = map[string]any{}
		}
		a.stored[p.ID()] = s
		return err
	}
	a.status[p.ID()] = result.Secrets
	if err := p.CommitConfiguration(s.Values); err != nil {
		return err
	}
	a.ready[p.ID()] = true
	return nil
}
func (a *admissionSettings) ConfigureAdmission(ctx context.Context, id string, enabled bool, values []byte, secrets map[string]string) (app.AdmissionInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.plugins[id]
	if p == nil || id == "password" {
		return app.AdmissionInfo{}, &state.Rejection{Code: "unavailable", Message: "admission plugin unavailable"}
	}
	a.ready[id] = false
	p.InvalidateConfiguration()
	fail := func(err error) (app.AdmissionInfo, error) { return a.info(id), err }
	var v map[string]any
	if len(values) > 6000 || json.Unmarshal(values, &v) != nil {
		return fail(&state.Rejection{Code: "invalid", Message: admission.ErrConfiguration.Error()})
	}
	schema, _ := admission.DecodeSchema(p.Identity().Config)
	q := admission.Configuration{Values: v, Secrets: secrets}
	// Every enable and every configuration edit requires an acknowledgement.
	configure := enabled || len(v) > 0 || len(secrets) > 0
	if configure {
		if err := schema.Validate(q); err != nil {
			return fail(&state.Rejection{Code: "invalid", Message: err.Error()})
		}
	}
	next := make(map[string]admissionStored, len(a.stored))
	for k, v := range a.stored {
		next[k] = v
	}
	next[id] = admissionStored{Enabled: enabled, Values: v}
	b, err := json.Marshal(next)
	if err != nil {
		return fail(err)
	}
	f, err := os.CreateTemp(a.dir, ".admission-*")
	if err != nil {
		return fail(err)
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return fail(err)
	}
	var result admission.ConfigurationStatus
	if configure {
		result, err = p.Configure(ctx, q)
		if err != nil {
			return fail(err)
		}
	}
	if err = a.persist(f.Name(), filepath.Join(a.dir, "admission.json")); err != nil {
		return fail(err)
	}
	a.stored = next
	if configure {
		a.status[id] = result.Secrets
		if err := p.CommitConfiguration(v); err != nil {
			return fail(err)
		}
		a.ready[id] = true
	}
	return a.info(id), nil
}

func (a *admissionSettings) AdmissionInfos() []app.AdmissionInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	infos := make([]app.AdmissionInfo, 0, len(a.plugins))
	for id := range a.plugins {
		infos = append(infos, a.info(id))
	}
	return infos
}
