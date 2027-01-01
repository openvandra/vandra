package app

import (
	"encoding/json"
	"strconv"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/autocompact"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) pluginConfigs() (map[string]configAdapter, error) {
	shipped, err := plugin.Shipped()
	if err != nil {
		return nil, err
	}
	return map[string]configAdapter{
		autocompact.ID: {
			schema: shipped[autocompact.ID].Settings,
			read:   readCompactConfig, write: a.writeCompactConfig,
			reason: a.compactSettingReason, inherit: inheritCompactConfig,
		},
	}, nil
}

func (a *App) compactSettingReason(s *apppb.Session, name string) string {
	if s != nil && name == "compactThreshold" {
		if _, ok := as[IdleCompactor](a.agent(s.GetAgent())); !ok || s.GetNativeTerminal() {
			return "This session does not support automatic compaction."
		}
	}
	return ""
}

func inheritCompactConfig(s *apppb.Session, parent configValues) error {
	text, _ := parent.values["compactRules"].(string)
	rules, err := autocompact.Parse(text, validAgentID, validModel)
	if err != nil {
		return err
	}
	target, matched := rules.Match(s.Agent, compactModel(s))
	if !matched && parent.values["compactThreshold"] == nil && s.CompactWindow > 0 {
		target = autocompact.Target{UseDefault: true}
	}
	if matched || target.UseDefault {
		if target.Percent != 0 && s.CompactWindow == 0 {
			parent.values["compactThreshold"] = nil
		} else {
			parent.values["compactThreshold"] = json.Number(strconv.FormatInt(target.Limit(s.CompactWindow), 10))
		}
	}
	return nil
}

func readCompactConfig(tx state.Tx, s *apppb.Session) (configValues, error) {
	var threshold *int32
	var priority *bool
	if s == nil {
		p, err := storedPolicy(tx)
		if err != nil {
			return configValues{}, err
		}
		threshold, priority = p.CompactThreshold, p.Enabled
	} else {
		threshold = s.CompactThreshold
		switch s.GetCompactPriority() {
		case "on", "off":
			priority = proto.Bool(s.GetCompactPriority() == "on")
		}
	}
	v := configValues{values: map[string]any{}}
	if s == nil {
		raw, ok, err := tx.Get(compactPolicies, "rules")
		if err != nil {
			return configValues{}, err
		}
		if ok {
			v.values["compactRules"] = string(raw)
		}
	}
	if threshold != nil {
		v.values["compactThreshold"] = json.Number(strconv.Itoa(int(*threshold)))
	}
	if priority != nil {
		v.values["compactPriority"] = *priority
	}
	return v, nil
}

func touchCompactConfig(tx state.Tx, id string) error {
	return touchConfig(tx, autocompact.ID, id)
}

func saveCompactPolicy(tx state.Tx, p *apppb.CompactPolicy) error {
	if err := putMessage(tx, compactPolicies, "default", p); err != nil {
		return err
	}
	return touchCompactConfig(tx, "")
}

func (a *App) writeCompactConfig(tx state.Tx, target configTarget, patch map[string]any) error {
	var threshold *int32
	if v, ok := patch["compactThreshold"].(json.Number); ok {
		n, err := strconv.ParseInt(string(v), 10, 32)
		if err != nil {
			return invalid("invalid compactThreshold")
		}
		if err := validateThreshold(int32(n)); err != nil {
			return err
		}
		threshold = proto.Int32(int32(n))
	}
	var priority *bool
	if v, ok := patch["compactPriority"].(bool); ok {
		priority = &v
	}
	_, changeThreshold := patch["compactThreshold"]
	_, changePriority := patch["compactPriority"]
	if target.session == nil {
		p, err := storedPolicy(tx)
		if err != nil {
			return err
		}
		if value, changed := patch["compactRules"]; changed {
			text, _ := value.(string)
			if _, err := autocompact.Parse(text, validAgentID, validModel); err != nil {
				return invalid(err.Error())
			}
			if text == "" {
				err = tx.Delete(compactPolicies, "rules")
			} else {
				err = tx.Put(compactPolicies, "rules", []byte(text))
			}
			if err != nil {
				return err
			}
		}
		if changeThreshold {
			p.CompactThreshold = threshold
		}
		if changePriority {
			p.Enabled = priority
		}
		return saveCompactPolicy(tx, p)
	}
	m := &apppb.UpdateSession{SessionId: target.session.Id, CompactThreshold: threshold}
	if changeThreshold && threshold == nil {
		m.CompactThreshold = proto.Int32(-1)
	}
	if changePriority {
		mode := "inherit"
		if priority != nil {
			mode = "off"
			if *priority {
				mode = "on"
			}
		}
		m.CompactPriority = &mode
	}
	return a.updateSessionCmd(tx, target.peer, m, nil)
}
