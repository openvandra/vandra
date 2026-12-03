package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/Bowl42/vandra/internal/admission"
	"github.com/Bowl42/vandra/internal/app"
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
}

func loadAdmissionSettings(dir string) (*admissionSettings, error) {
	a := &admissionSettings{dir: dir, plugins: map[string]*admission.Plugin{}, stored: map[string]admissionStored{}, status: map[string]map[string]bool{}}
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
	return a.stored[id].Enabled
}
func (a *admissionSettings) info(id string) app.AdmissionInfo {
	p := a.plugins[id]
	s := a.stored[id]
	b, _ := json.Marshal(s.Values)
	identity := p.Identity()
	return app.AdmissionInfo{ID: id, Name: identity.Name, Enabled: s.Enabled, Schema: identity.Config, Values: b, Secrets: a.status[id]}
}
func (a *admissionSettings) add(ctx context.Context, p *admission.Plugin) error {
	a.plugins[p.ID()] = p
	s, ok := a.stored[p.ID()]
	if !ok {
		a.stored[p.ID()] = admissionStored{Values: map[string]any{}}
		return nil
	}
	result, err := p.Configure(ctx, admission.Configuration{Values: s.Values})
	if err != nil {
		s.Enabled = false
		schema, _ := admission.DecodeSchema(p.Identity().Config)
		if schema.Validate(admission.Configuration{Values: s.Values}) != nil {
			s.Values = map[string]any{}
		}
		a.stored[p.ID()] = s
		return err
	}
	a.status[p.ID()] = result.Secrets
	return nil
}
func (a *admissionSettings) ConfigureAdmission(ctx context.Context, id string, enabled bool, values []byte, secrets map[string]string) (app.AdmissionInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.plugins[id]
	if p == nil || id == "password" {
		return app.AdmissionInfo{}, errors.New("admission plugin unavailable")
	}
	var v map[string]any
	if len(values) > 6000 || json.Unmarshal(values, &v) != nil {
		return app.AdmissionInfo{}, admission.ErrConfiguration
	}
	schema, _ := admission.DecodeSchema(p.Identity().Config)
	q := admission.Configuration{Values: v, Secrets: secrets}
	// Disabling an unconfigured plugin needs no values or plugin mutation.
	oldValues, _ := json.Marshal(a.stored[id].Values)
	newValues, _ := json.Marshal(v)
	configure := len(secrets) > 0 || !bytes.Equal(oldValues, newValues)
	if enabled && len(v) == 0 {
		configure = true
	}
	if configure {
		if err := schema.Validate(q); err != nil {
			return app.AdmissionInfo{}, err
		}
	}
	next := make(map[string]admissionStored, len(a.stored))
	for k, v := range a.stored {
		next[k] = v
	}
	next[id] = admissionStored{Enabled: enabled, Values: v}
	b, err := json.Marshal(next)
	if err != nil {
		return app.AdmissionInfo{}, err
	}
	f, err := os.CreateTemp(a.dir, ".admission-*")
	if err != nil {
		return app.AdmissionInfo{}, err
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
		return app.AdmissionInfo{}, err
	}
	var result admission.ConfigurationStatus
	if configure {
		result, err = p.Configure(ctx, q)
		if err != nil {
			return app.AdmissionInfo{}, err
		}
	}
	if err = os.Rename(f.Name(), filepath.Join(a.dir, "admission.json")); err != nil {
		return app.AdmissionInfo{}, err
	}
	a.stored = next
	if configure {
		a.status[id] = result.Secrets
	}
	return a.info(id), nil
}
