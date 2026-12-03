package admission

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
)

// ServePassword runs the shipped password plugin. initialize supplies the Node
// directory; only this process reads or writes password.json.
func ServePassword(in io.Reader, out io.Writer) error {
	var e *entry
	return Serve(in, out, func(method string, params json.RawMessage) (any, error) {
		if method == "initialize" {
			if e != nil {
				return nil, errors.New("already initialized")
			}
			var init struct {
				Dir string `json:"dir"`
			}
			if json.Unmarshal(params, &init) != nil || init.Dir == "" {
				return nil, errors.New("missing directory")
			}
			var err error
			e, err = loadEntry(init.Dir)
			return Identity{ID: "password", Name: "Node password", Capabilities: []string{"knock"}, Config: json.RawMessage(`{"type":"object"}`)}, err
		}
		if e == nil {
			return nil, errors.New("not initialized")
		}
		switch method {
		case "verify":
			var v Verification
			if json.Unmarshal(params, &v) != nil {
				return nil, errors.New("invalid verification")
			}
			key, err := hex.DecodeString(v.DevicePublicKey)
			if err != nil || len(key) != 32 || len(v.Evidence) > MaxEvidence || len(v.Origin) > 2048 {
				return nil, errors.New("invalid verification")
			}
			return Decision{Allow: e.check(string(v.Evidence)), Subject: ""}, nil
		case "password.set":
			var q struct {
				Password string `json:"password"`
			}
			if json.Unmarshal(params, &q) != nil {
				return nil, errors.New("invalid password")
			}
			if err := e.change(q.Password); err != nil {
				return nil, err
			}
			return struct {
				Enabled bool `json:"enabled"`
			}{e.enabled()}, nil
		case "password.status":
			return struct {
				Enabled bool `json:"enabled"`
			}{e.enabled()}, nil
		default:
			return nil, errors.New("unknown method")
		}
	})
}
