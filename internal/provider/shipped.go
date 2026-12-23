package provider

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

type View struct {
	Destination string
	Credential  bool
	Models      []string
	Status      json.RawMessage
}

type Lookup func(entry string, revision uint64) (View, bool)

type Plugin struct {
	manifest Manifest
	lookup   Lookup
}

func New(kind string, lookup Lookup) (*Plugin, error) {
	manifest, err := Shipped(kind)
	if err != nil || lookup == nil {
		return nil, ErrManifest
	}
	return &Plugin{manifest, lookup}, nil
}

type request struct {
	Entry    string `json:"entry"`
	Revision uint64 `json:"entry_revision"`
	Context  string `json:"context,omitempty"`
	Dialect  string `json:"dialect,omitempty"`
	Attempt  string `json:"attempt,omitempty"`
	Agent    string `json:"agent,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Tag      string `json:"session_tag,omitempty"`
}

var ErrRequest = errors.New("invalid provider call")

func (plugin *Plugin) Call(ctx context.Context, method string, params json.RawMessage, host Host) (json.RawMessage, error) {
	var call request
	if !strict(params, &call) || len(call.Entry) != 26 || call.Revision == 0 {
		return nil, ErrRequest
	}
	view, ok := plugin.lookup(call.Entry, call.Revision)
	if !ok || plugin.manifest.Kind == Bridge && view.Credential {
		return nil, ErrRequest
	}
	if method == "provider/status" && call.Context != "" {
		if plugin.manifest.Status == "observed" && len(view.Status) > 0 && len(view.Status) <= 8192 {
			return view.Status, nil
		}
		return json.Marshal(map[string]any{"health": "unknown", "windows": []any{}, "observed_at_ms": time.Now().UnixMilli()})
	}
	if !slices.Contains(plugin.manifest.Dialects, call.Dialect) {
		return nil, ErrRequest
	}
	switch method {
	case "provider/prepare":
		if call.Context != "" || call.Attempt == "" || call.Tag == "" || call.Agent == "" || call.Model == "" || len(view.Destination) > 512 {
			return nil, ErrRequest
		}
		if plugin.manifest.Kind == ClaudeAccount {
			if !view.Credential {
				return nil, ErrRequest
			}
			view.Destination = "https://api.anthropic.com"
		}
		return json.Marshal(map[string]any{"destination": view.Destination, "credential": view.Credential})
	case "provider/models":
		if call.Context == "" {
			return nil, ErrRequest
		}
		ids := view.Models
		if plugin.manifest.Models == "fetched" && ids == nil {
			if host == nil || !view.Credential {
				return nil, ErrRequest
			}
			var err error
			ids, err = Models(ctx, host)
			if err != nil {
				return nil, err
			}
		}
		if len(ids) > 256 {
			return nil, ErrRequest
		}
		models := make([]map[string]string, 0, len(ids))
		for _, id := range ids {
			if len(id) == 0 || len(id) > 128 {
				return nil, ErrRequest
			}
			models = append(models, map[string]string{"id": id})
		}
		return json.Marshal(map[string]any{"models": models, "fresh_ms": 3600000})
	default:
		return nil, ErrRequest
	}
}
