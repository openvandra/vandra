package autocompact

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/openvandra/vandra/internal/app/internal/plugin"
)

// Policy binds the single compact_policy contribution to its declared settings.
// The host owns the session and queue. The contribution decides when to request a compact command.
type Policy struct {
	Manifest  *plugin.Manifest `json:"-"`
	Threshold string           `json:"threshold"`
	Rules     string           `json:"rules"`
	Priority  string           `json:"priority"`
}

func Bind(manifests map[string]*plugin.Manifest) (*Policy, error) {
	var policy *Policy
	for _, m := range manifests {
		raw, ok := m.Contributes[plugin.KindCompactPolicy]
		if !ok {
			continue
		}
		if policy != nil {
			return nil, fmt.Errorf("multiple compact_policy contributions")
		}
		p := &Policy{Manifest: m}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(p); err != nil {
			return nil, fmt.Errorf("%s: invalid compact_policy: %w", m.ID, err)
		}
		if m.Driver != plugin.DriverInproc || m.Settings == nil || m.Settings.Node == nil || m.Settings.Session == nil {
			return nil, fmt.Errorf("%s: expected an in-process policy with Node and session settings", m.ID)
		}
		node, session := m.Settings.Node.Fields, m.Settings.Session.Fields
		limit, priority, rules := node[p.Threshold], node[p.Priority], node[p.Rules]
		if limit == nil || limit.Type != "integer" || session[p.Threshold] != limit || limit.Default != json.Number(strconv.Itoa(Default)) ||
			priority == nil || priority.Type != "boolean" || session[p.Priority] != priority || priority.Default != true ||
			rules == nil || rules.Type != "string" || rules.Secret || session[p.Rules] != nil || len(node) != 3 || len(session) != 2 {
			return nil, fmt.Errorf("%s: invalid compact_policy field bindings", m.ID)
		}
		if table := rules.UI.Table; table != nil && (len(table.Columns) != 3 || table.Columns[1].Separator != "/" || table.Columns[2].Separator != "=") {
			return nil, fmt.Errorf("%s: invalid agent/model rule format", m.ID)
		}
		policy = p
	}
	return policy, nil
}

func Resolve(rules Rules, agent, model string, override, fallback *int32) Target {
	if override != nil {
		return Target{Tokens: *override}
	}
	if target, ok := rules.Match(agent, model); ok {
		return target
	}
	if fallback != nil {
		return Target{Tokens: *fallback}
	}
	return Target{Tokens: Default, UseDefault: true}
}
