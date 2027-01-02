package plugin

import (
	"encoding/json"
	"fmt"
)

// Kind is an extension point a plugin contributes to.
type Kind string

const (
	KindAgent         Kind = "agent"
	KindCompactPolicy Kind = "compact_policy"
	KindRouter        Kind = "router"
	KindAdmission     Kind = "admission"
	KindApprovals     Kind = "approvals"
	KindNoticePolicy  Kind = "notice_policy"
	KindChannels      Kind = "channels"
	KindTools         Kind = "tools"
	KindCommands      Kind = "commands"
	KindViews         Kind = "views"
	KindEvents        Kind = "events"
	KindConsensus     Kind = "consensus"
	KindProviderPlane Kind = "provider_plane"
)

// Bounds on what one manifest contributes.
const (
	maxTools      = 32
	maxCommands   = 16
	maxChannels   = 8
	maxEventTypes = 64
	maxViews      = 16
)

// Contributes is the static set of what a plugin contributes, by kind.
// Each value is the extension point's own declaration, which that
// extension point reads; here only its count and names are checked.
type Contributes map[Kind]json.RawMessage

// named is an entry of a list contribution: a tool or command has a
// name, a channel or view an id, and never the other.
type named struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// listKinds are the kinds declared as a list of named entries, with their
// bounds and whether an entry is named by "name" (else by "id").
var listKinds = map[Kind]struct {
	max    int
	byName bool
}{
	KindTools: {maxTools, true}, KindCommands: {maxCommands, true},
	KindChannels: {maxChannels, false}, KindViews: {maxViews, false},
}

// singleKinds are the kinds declared as one object.
var singleKinds = map[Kind]bool{
	KindCompactPolicy: true, KindAgent: true, KindRouter: true, KindAdmission: true,
	KindApprovals: true, KindNoticePolicy: true, KindConsensus: true, KindProviderPlane: true,
}

// exclusiveKinds are singleton slots: at most one instance contributing that
// kind may be enabled at a time.
var exclusiveKinds = map[Kind]bool{
	KindProviderPlane: true,
}

// IsExclusiveKind reports whether at most one plugin of kind k may be enabled
// simultaneously.
func IsExclusiveKind(k Kind) bool { return exclusiveKinds[k] }

// legacyKind is the one kind each legacy driver contributes.
var legacyKind = map[Driver]Kind{
	DriverAgent: KindAgent, DriverACP: KindAgent,
	DriverRouter: KindRouter, DriverAdmission: KindAdmission,
	DriverProvider: KindProviderPlane,
}

func checkContributes(c Contributes, driver Driver, id string) error {
	if len(c) == 0 {
		return fmt.Errorf("contributes: nothing")
	}
	for kind, raw := range c {
		list, isList := listKinds[kind]
		switch {
		case isList:
			if err := checkList(kind, raw, list.max, list.byName, id); err != nil {
				return err
			}
		case kind == KindEvents:
			var ev struct {
				Types []string `json:"types"`
			}
			if err := json.Unmarshal(raw, &ev); err != nil {
				return fmt.Errorf("contributes.events: %w", err)
			}
			if len(ev.Types) == 0 || len(ev.Types) > maxEventTypes {
				return fmt.Errorf("contributes.events: one to %d types", maxEventTypes)
			}
		case singleKinds[kind]:
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
				return fmt.Errorf("contributes.%s: an object", kind)
			}
		default:
			return fmt.Errorf("contributes: unknown kind %q", kind)
		}
	}
	// An agent runs as a process of its own, through its own protocol.
	if _, ok := c[KindAgent]; ok && driver != DriverAgent && driver != DriverACP {
		return fmt.Errorf("contributes.agent: needs driver %s or %s", DriverAgent, DriverACP)
	}
	if want, ok := legacyKind[driver]; ok {
		if _, has := c[want]; len(c) != 1 || !has {
			return fmt.Errorf("contributes: driver %s contributes exactly %s", driver, want)
		}
	}
	// Only envelope/1 multiplexes several contributions over one process;
	// an in-process plugin is one function per extension point.
	if len(c) > 1 && driver != DriverEnvelope {
		return fmt.Errorf("contributes: several kinds need driver %s", DriverEnvelope)
	}
	return nil
}

func checkList(kind Kind, raw json.RawMessage, bound int, byName bool, id string) error {
	var list []named
	if err := json.Unmarshal(raw, &list); err != nil {
		return fmt.Errorf("contributes.%s: a list of named entries: %w", kind, err)
	}
	if len(list) == 0 || len(list) > bound {
		return fmt.Errorf("contributes.%s: one to %d entries", kind, bound)
	}
	seen := map[string]bool{}
	for _, e := range list {
		key, other := e.ID, e.Name
		if byName {
			key, other = e.Name, e.ID
		}
		ok := other == "" && !seen[key]
		switch kind {
		case KindTools:
			ok = ok && validToolName(id, key)
		default:
			ok = ok && ValidID(key)
		}
		if !ok {
			return fmt.Errorf("contributes.%s: %q is not a distinct valid name", kind, key)
		}
		seen[key] = true
	}
	return nil
}
