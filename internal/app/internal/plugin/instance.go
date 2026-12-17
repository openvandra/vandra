package plugin

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

const instancePrefix = "instance/"

// Instance is a plugin installed in the Network, as its control document
// entry has it.
type Instance struct {
	ID string `json:"id"`
	// Generation is the active install generation; Removed says there is
	// none.
	Generation Generation `json:"generation"`
	Removed    bool       `json:"removed,omitempty"`
	// Ended are its earlier generations, newest last, at most 8.
	Ended []Generation `json:"ended,omitempty"`
	// Permissions are what its manifest asks for: no grant is wider.
	Permissions []Request `json:"permissions,omitempty"`
}

// ErrStaleGeneration is an operation naming a generation that is not the
// instance's active one.
var ErrStaleGeneration = errors.New("plugin: not the instance's active generation")

func loadInstance(ctx context.Context, r registrar.Registrar, id string) (Instance, error) {
	e, err := r.Get(ctx, instancePrefix+id)
	if err != nil {
		return Instance{}, err
	}
	if e.Revision == 0 {
		return Instance{}, ErrStaleGeneration
	}
	var in Instance
	if err := json.Unmarshal(e.Value, &in); err != nil {
		return Instance{}, err
	}
	return in, nil
}

// active answers the instance id if gen is its active generation.
func active(ctx context.Context, r registrar.Registrar, id string, gen Generation) (Instance, error) {
	in, err := loadInstance(ctx, r, id)
	if err != nil {
		return Instance{}, err
	}
	if in.Removed || in.Generation != gen {
		return Instance{}, ErrStaleGeneration
	}
	return in, nil
}

func (in Instance) requests(name string) bool {
	for _, r := range in.Permissions {
		if r.Name == name {
			return true
		}
	}
	return false
}
