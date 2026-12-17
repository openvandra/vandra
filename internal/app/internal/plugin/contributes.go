package plugin

import (
	"encoding/json"
	"fmt"
)

// Kind is an extension point a plugin contributes to.
type Kind string

const (
	KindAgent        Kind = "agent"
	KindRouter       Kind = "router"
	KindAdmission    Kind = "admission"
	KindApprovals    Kind = "approvals"
	KindNoticePolicy Kind = "notice_policy"
	KindChannels     Kind = "channels"
	KindTools        Kind = "tools"
	KindCommands     Kind = "commands"
	KindViews        Kind = "views"
	KindEvents       Kind = "events"
	KindConsensus    Kind = "consensus"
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
// name, a channel or view an id.
type named struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

func (n named) key() string { return n.Name + n.ID }

// listKinds are the kinds declared as a list of named entries, with their
// bounds.
var listKinds = map[Kind]int{
	KindTools: maxTools, KindCommands: maxCommands,
	KindChannels: maxChannels, KindViews: maxViews,
}

// singleKinds are the kinds declared as one object.
var singleKinds = map[Kind]bool{
	KindAgent: true, KindRouter: true, KindAdmission: true,
	KindApprovals: true, KindNoticePolicy: true, KindConsensus: true,
}

// legacyKind is the one kind each legacy driver contributes.
var legacyKind = map[Driver]Kind{
	DriverAgent: KindAgent, DriverACP: KindAgent,
	DriverRouter: KindRouter, DriverAdmission: KindAdmission,
}

func checkContributes(c Contributes, driver Driver) error {
	if len(c) == 0 {
		return fmt.Errorf("contributes: nothing")
	}
	for kind, raw := range c {
		switch {
		case listKinds[kind] > 0:
			var list []named
			if err := json.Unmarshal(raw, &list); err != nil {
				return fmt.Errorf("contributes.%s: a list of named entries: %w", kind, err)
			}
			if len(list) == 0 || len(list) > listKinds[kind] {
				return fmt.Errorf("contributes.%s: one to %d entries", kind, listKinds[kind])
			}
			seen := map[string]bool{}
			for _, e := range list {
				if (e.Name == "") == (e.ID == "") || !ValidID(e.key()) || seen[e.key()] {
					return fmt.Errorf("contributes.%s: %q is not a distinct valid name", kind, e.key())
				}
				seen[e.key()] = true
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
