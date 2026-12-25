package node

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
)

type UpdateNode struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Local bool   `json:"local"`
}

type UpdateRequest struct {
	Key     string               `json:"key"`
	Check   bool                 `json:"check,omitempty"`
	Install *apppb.PlannedUpdate `json:"install,omitempty"`
}

func (n *nodeOwners) update(ctx context.Context, request string) (string, error) {
	owners := n.roster.Owners()
	if request == "update nodes" {
		nodes := make([]UpdateNode, 0, len(owners))
		for _, o := range owners {
			nodes = append(nodes, UpdateNode{Key: hex.EncodeToString(o.SigningKey[:]), Name: o.Name, Local: o.SigningKey == n.signer.Public()})
		}
		b, err := json.Marshal(nodes)
		return string(b), err
	}
	var q UpdateRequest
	if json.Unmarshal([]byte(strings.TrimPrefix(request, "update ")), &q) != nil || (q.Check && q.Install != nil) {
		return "", errors.New("invalid update request")
	}
	// Resolve the full signing key again on every request, including after
	// restart. A changed name or a removed owner must never redirect an install.
	for _, o := range owners {
		if hex.EncodeToString(o.SigningKey[:]) != q.Key {
			continue
		}
		if o.Conflict {
			return "", errors.New("conflicting Node identity")
		}
		status, err := n.application.OwnerUpdate(ctx, o.Node, q.Check, q.Install)
		if err != nil {
			return "", err
		}
		b, err := json.Marshal(status)
		if len(b) >= maxControlAnswer {
			return "", errors.New("update status exceeds the control limit")
		}
		return string(b), err
	}
	return "", errors.New("the Node is no longer an owner of this Network")
}
