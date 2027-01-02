package plugin

import (
	"context"
	"encoding/json"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

const instancePrefix = registrar.InstancePrefix

// Instance is a plugin installed in the Network, as its control document
// entry has it.
type Instance struct {
	ID string `json:"id"`
	// Generation is the active install generation; Removed says there is
	// none.
	Generation Generation `json:"generation"`
	Removed    bool       `json:"removed,omitempty"`
	// Disabled says a person or a token stopped it: it does not run, and
	// only a person enables it again.
	Disabled     bool              `json:"disabled,omitempty"`
	EnabledAfter map[string]uint64 `json:"enabled_after,omitempty"`
	// Permissions are what its manifest asks for: no grant is wider.
	Permissions []Request `json:"permissions,omitempty"`
	// ContributionKind records the primary kind for non-shipped instances so
	// exclusive slot checks (e.g. provider_plane) work without a shipped manifest.
	ContributionKind Kind `json:"kind,omitempty"`

	// revision is the entry's revision as read.
	revision registrar.Revision
}

// ErrStaleGeneration is an operation naming a generation that is not the
// instance's active one.
var ErrStaleGeneration = registrar.ErrStaleGeneration

func loadInstance(ctx context.Context, r registrar.Registrar, id string) (Instance, error) {
	e, err := r.Get(ctx, instancePrefix+id)
	if err != nil {
		return Instance{}, err
	}
	return decodeInstance(e)
}

func decodeInstance(e registrar.Entry) (Instance, error) {
	if e.Revision == (registrar.Revision{}) {
		return Instance{}, ErrStaleGeneration
	}
	var in Instance
	if err := json.Unmarshal(e.Value, &in); err != nil {
		return Instance{}, err
	}
	in.revision = e.Revision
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

// request answers what the manifest asks of permission name.
func (in Instance) request(name string) (Request, bool) {
	for _, r := range in.Permissions {
		if r.Name == name {
			return r, true
		}
	}
	return Request{}, false
}

// sameConstraints reports whether a and b bound a permission alike.
func sameConstraints(a, b map[string]json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ja) == string(jb)
}
