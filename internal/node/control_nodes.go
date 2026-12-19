package node

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app"
)

// NodeOwner is an owner and its current connection status.
type NodeOwner struct {
	Name       string   `json:"name"`
	SigningKey string   `json:"signing_key"`
	Endpoints  []string `json:"endpoints"`
	// Path is how this Node reaches it: "direct", "forwarded" or "relayed";
	// empty when not connected.
	Path  string `json:"path"`
	Via   string `json:"via"`
	RTTMs int64  `json:"rtt_ms"`
}

type nodeOwners struct {
	application *app.App
	roster      *keywire.Roster
	networkID   keywire.NetworkID
	signer      keywire.Signer
	network     *keywire.Network
}

func (n *nodeOwners) list() []NodeOwner {
	owners := n.roster.Owners()
	prefixes := make(map[string]string, len(owners))
	for _, o := range owners {
		prefixes[hex.EncodeToString(o.NoiseKey[:])] = hex.EncodeToString(o.SigningKey[:6])
	}
	list := make([]NodeOwner, 0, len(owners))
	for _, o := range owners {
		list = append(list, nodeOwner(o, n.path(o.NoiseKey), prefixes))
	}
	return list
}

func nodeOwner(owner keywire.Owner, path keywire.Path, prefixes map[string]string) NodeOwner {
	var via string
	switch path.Kind {
	case "forwarded":
		via = prefixes[path.Via]
	case "relayed":
		// URLs may include credentials or private paths.
		if relay, err := url.Parse(path.Via); err == nil {
			via = relay.Host
		}
	}
	return NodeOwner{
		Name: owner.Name, SigningKey: hex.EncodeToString(owner.SigningKey[:]), Endpoints: owner.Endpoints,
		Path: path.Kind, Via: via, RTTMs: (path.RTT + time.Millisecond - 1).Milliseconds(),
	}
}

func (n *nodeOwners) path(key keywire.Key) keywire.Path {
	if n.network == nil {
		return keywire.Path{}
	}
	return n.network.Path(key)
}

func (n *nodeOwners) remove(prefix string) (string, error) {
	if len(prefix) < 4 || len(prefix) > 64 {
		return "", errors.New("key prefix must be 4 to 64 hex characters")
	}
	prefix = strings.ToLower(prefix)
	for _, c := range prefix {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return "", errors.New("key prefix must contain only hex characters")
		}
	}
	var target keywire.Owner
	matches := 0
	for _, owner := range n.roster.Owners() {
		if strings.HasPrefix(hex.EncodeToString(owner.SigningKey[:]), prefix) {
			target = owner
			matches++
		}
	}
	if matches == 0 {
		return "", fmt.Errorf("no owner matches %s", prefix)
	}
	if matches > 1 {
		return "", fmt.Errorf("prefix %s matches %d owners", prefix, matches)
	}
	if err := removeOwnerWithApp(n.roster, n.networkID, n.signer, target, nil); err != nil {
		return "", err
	}
	return fmt.Sprintf("removed %.12s", hex.EncodeToString(target.SigningKey[:])), nil
}

func answerNodes(owners *nodeOwners, request string) (string, error) {
	if request == "nodes" {
		b, err := json.Marshal(owners.list())
		return string(b), err
	}
	return owners.remove(strings.TrimPrefix(request, "nodes remove "))
}
