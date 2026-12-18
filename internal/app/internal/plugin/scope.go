package plugin

import "fmt"

// Scope is what a grant reaches: the whole Network, or one Node, project
// or session in it.
type Scope struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}

// Network is the scope of the whole Network.
var Network = Scope{Kind: "network"}

func (s Scope) check() error {
	switch s.Kind {
	case "network":
		if s.ID != "" {
			return fmt.Errorf("scope: network names nothing")
		}
	case "node", "project", "session":
		if s.ID == "" || len(s.ID) > 1024 {
			return fmt.Errorf("scope: %s needs an id", s.Kind)
		}
	default:
		return fmt.Errorf("scope: unknown %q", s.Kind)
	}
	return nil
}

// Target is what a use of a grant acts on: its Node, and its project and
// session if it has them.
type Target struct {
	Node, Project, Session string
	// Asks is, by constraint, what the use asks for: the method, the
	// target, the event type. A constraint listing values bounds it to
	// one of them; one of another shape (bounds, rate) is checked by the
	// permission's own check.
	Asks map[string]string
}

// covers reports whether s reaches t.
func (s Scope) covers(t Target) bool {
	switch s.Kind {
	case "network":
		return true
	case "node":
		return t.Node == s.ID
	case "project":
		return t.Project == s.ID
	case "session":
		return t.Session == s.ID
	}
	return false
}
