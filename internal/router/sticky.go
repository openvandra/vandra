package router

import (
	"encoding/json"
	"errors"
	"io"
)

// Sticky changes upstream only on an explicit unreachable observation.
// Limits never affect selection, including exhausted subscription windows.
func Sticky(r RouteRequest) RouteDecision {
	previous := r.Pick
	if r.Previous != "" {
		previous = r.Previous
	}
	found := false
	for _, c := range r.Candidates {
		if c.ID == previous {
			found = true
		}
		if c.ID == previous && (c.Reachable == nil || *c.Reachable) {
			return RouteDecision{Candidate: previous}
		}
	}
	if !found {
		return RouteDecision{Candidate: r.Pick}
	}
	d := RouteDecision{}
	for _, c := range r.Candidates {
		if c.Reachable != nil && *c.Reachable {
			if d.Candidate == "" {
				d.Candidate = c.ID
			} else if len(d.Fallbacks) < MaxFallbacks {
				d.Fallbacks = append(d.Fallbacks, c.ID)
			}
		}
	}
	if d.Candidate == "" {
		d.Candidate = r.Pick
	}
	return d
}
func ServeSticky(in io.Reader, out io.Writer) error {
	return Serve(in, out, func(method string, raw json.RawMessage) (any, error) {
		switch method {
		case "initialize":
			return RouterInfo{ID: "sticky", Name: "Sticky", Capabilities: []string{}}, nil
		case "route":
			var r RouteRequest
			if err := json.Unmarshal(raw, &r); err != nil {
				return nil, err
			}
			if err := ValidateRequest(r); err != nil {
				return nil, err
			}
			return Sticky(r), nil
		default:
			return nil, errors.New("router: unknown method")
		}
	})
}
