package gates

import (
	"encoding/json"
	"errors"
	"io"
)

// Evidence is private pipeline output. Never publish raw run or approval IDs.
type Evidence struct {
	Digest    string
	Enabled   bool
	Platforms []string
	Versions  map[string]string
	Passed    map[string]string
	Approval  string
}

func Generate(commit string, in io.Reader) ([]byte, error) {
	src, on, err := Inspect(commit, "")
	if err != nil {
		return nil, err
	}
	var e Evidence
	if !on || json.NewDecoder(io.LimitReader(in, 65536)).Decode(&e) != nil || !e.Enabled || e.Approval == "" || e.Digest != src.Digest {
		return nil, errors.New("expected approved evidence for enabled tree")
	}
	r := Record{Digest: src.Digest, Enabled: true, Versions: e.Versions, Platforms: e.Platforms, Tests: map[string]string{}, Approval: Sum([]byte(e.Approval))}
	for _, id := range Required {
		if e.Passed[id] == "" {
			return nil, errors.New("incomplete Exit acceptance")
		}
		r.Tests[id] = Sum([]byte(e.Passed[id]))
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, err
	}
	return b, Validate(src.Digest, b)
}
