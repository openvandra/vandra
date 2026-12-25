package registrar

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
)

type History struct {
	Active map[string]string
	Ended  map[string][]string
}

func (m *Machine) History() History {
	h := History{Active: maps.Clone(m.active), Ended: maps.Clone(m.ended)}
	for i, ids := range h.Ended {
		h.Ended[i] = slices.Clone(ids)
	}
	return h
}

func (h History) Valid() bool {
	if len(h.Ended) > 4096 || len(h.Active) > 4096 {
		return false
	}
	for i, g := range h.Active {
		if !field(i) || !field(g) {
			return false
		}
	}
	for i, ids := range h.Ended {
		if !field(i) || len(ids) > 8 {
			return false
		}
		for j, g := range ids {
			if !field(g) || g == h.Active[i] || slices.Contains(ids[:j], g) {
				return false
			}
		}
	}
	b, err := json.Marshal(h)
	return err == nil && len(b) <= 512<<10
}

// Generation order is proved only by the winner's retained history.
func (h History) Compare(other History, origin uint64, held *Restrictions) error {
	if !other.Valid() {
		return ErrInvalid
	}
	for i, g := range h.Active {
		seen := other.Active[i]
		if seen == g {
			continue
		}
		ended := other.Ended[i]
		if seen == "" && len(ended) > 0 {
			seen = ended[len(ended)-1]
		}
		if seen == "" {
			continue
		}
		var evidence Evidence
		for _, id := range append(slices.Clone(ended), seen) {
			if id != g && !slices.Contains(h.Ended[i], id) {
				evidence = evidence.Join(Evidence{Ended: []string{id}})
			}
		}
		if len(evidence.Ended) == 0 && !slices.Contains(ended, g) {
			continue
		}
		r := Restriction{Instance: i, Generation: g, Effect: "isolate", Origin: strconv.FormatUint(origin, 16), Hi: 1}
		if code := held.MergeIsolation(i, g, evidence, &r); code != CodeOK {
			return (Result{Code: code}).Err()
		}
	}
	return nil
}

func (m *Machine) nextHistory(i, g string, conflicts []string) ([]string, error) {
	old := m.active[i]
	ended := slices.Clone(m.ended[i])
	if g != "" && (slices.Contains(ended, g) || slices.Contains(conflicts, g)) {
		return nil, ErrStaleGeneration
	}
	if old != "" && old != g {
		for _, id := range append(slices.Clone(conflicts), old) {
			ended = slices.DeleteFunc(ended, func(existing string) bool { return existing == id })
			ended = append(ended, id)
		}
		ended = ended[max(0, len(ended)-8):]
	}
	h := m.History()
	if g == "" {
		delete(h.Active, i)
	} else {
		h.Active[i] = g
	}
	if len(ended) > 0 {
		if h.Ended == nil {
			h.Ended = map[string][]string{}
		}
		h.Ended[i] = ended
	}
	if !h.Valid() {
		return nil, ErrFull
	}
	return ended, nil
}

func (m *Machine) keepHistory(i string, ended []string) {
	if len(ended) == 0 {
		return
	}
	if m.ended == nil {
		m.ended = map[string][]string{}
	}
	m.ended[i] = ended
	m.dirty.restrictions = true
}

func (m *Machine) ActiveGeneration(i, g string) bool { return g != "" && m.active[i] == g }
