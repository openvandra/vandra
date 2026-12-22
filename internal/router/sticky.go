package router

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
