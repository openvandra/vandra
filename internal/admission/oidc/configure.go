package oidc

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/openvandra/vandra/internal/admission"
)

var configSchema = json.RawMessage(`{"type":"object","required":["origin","providers"],"properties":{"origin":{"type":"string","title":"Node HTTPS origin","maxLength":2048},"clients":{"type":"string","title":"Trusted web client origins","description":"Comma-separated HTTPS origins","maxLength":2048},"providers":{"type":"array","title":"Providers","maxItems":8,"items":{"type":"object","required":["id","issuer","clientId","subjects","clientSecret"],"properties":{"id":{"type":"string","title":"Provider ID","maxLength":24},"name":{"type":"string","title":"Display name","maxLength":100},"issuer":{"type":"string","title":"Issuer URL","maxLength":2048},"clientId":{"type":"string","title":"Client ID","maxLength":256},"subjects":{"type":"string","title":"Allowed subjects","description":"Comma-separated subject IDs","maxLength":1024},"clientSecret":{"type":"string","title":"Client secret","maxLength":1024,"secret":true}}}}}}`)

func loadSecrets(dir string) (map[string]string, error) {
	f, err := os.Open(filepath.Join(dir, "secrets.json"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, errors.New("cannot read OIDC secrets")
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil || len(b) > 16384 {
		return nil, errors.New("cannot read OIDC secrets")
	}
	var secrets map[string]string
	if json.Unmarshal(b, &secrets) != nil || secrets == nil || len(secrets) > 8 {
		return nil, errors.New("invalid OIDC secrets")
	}
	return secrets, nil
}
func configure(raw json.RawMessage, dir string, previous map[string]string) (*OIDCConfig, map[string]string, admission.ConfigurationStatus, error) {
	var q admission.Configuration
	schema, _ := admission.DecodeSchema(configSchema)
	if json.Unmarshal(raw, &q) != nil || schema.Validate(q) != nil {
		return nil, nil, admission.ConfigurationStatus{}, errors.New("invalid OIDC configuration")
	}
	b, _ := json.Marshal(q.Values)
	var s settings
	if json.Unmarshal(b, &s) != nil {
		return nil, nil, admission.ConfigurationStatus{}, errors.New("invalid OIDC values")
	}
	next := map[string]string{}
	status := admission.ConfigurationStatus{Secrets: map[string]bool{}}
	for i, p := range s.Providers {
		path := "/providers/" + strconv.Itoa(i) + "/clientSecret"
		value, ok := q.Secrets[path]
		if !ok {
			value = previous[p.ID]
		}
		next[p.ID] = value
		status.Secrets[path] = value != ""
	}
	cfg, err := configured(s, next)
	if err != nil {
		return nil, nil, status, err
	}
	b, _ = json.Marshal(next)
	f, err := os.CreateTemp(dir, ".secrets-*")
	if err != nil {
		return nil, nil, status, errors.New("cannot save OIDC secrets")
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, "secrets.json"))
	}
	if err != nil {
		return nil, nil, status, errors.New("cannot save OIDC secrets")
	}
	return cfg, next, status, nil
}
