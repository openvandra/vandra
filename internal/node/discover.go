package node

import (
	"context"
	"encoding/hex"
	"net/url"
	"time"

	"github.com/openvandra/keywire/go/nodekit/lan"
)

// Found is a Node advertising on the local network, with the link to join
// it by knocking.
type Found struct {
	Name string `json:"name"`
	Key  string `json:"key"`
	Link string `json:"link"`
	// Network is the Network's id, which its Nodes share, and NetworkName
	// its name, where the Node says it.
	Network     string `json:"network"`
	NetworkName string `json:"networkName,omitempty"`
}

// Discover looks for Nodes on the local network for up to wait.
func Discover(ctx context.Context, wait time.Duration) ([]Found, error) {
	nodes, err := lan.Discover(ctx, lanService, wait)
	list := make([]Found, 0, len(nodes))
	for _, node := range nodes {
		list = append(list, discoveredNode(node))
	}
	return list, err
}

// discoveredNode turns the keywire endpoint into a link to the web client.
func discoveredNode(node lan.Found) Found {
	endpoint, _ := url.Parse(node.URL)
	endpoint.Scheme, endpoint.Path = "http", "/"
	endpoint.RawPath, endpoint.RawQuery, endpoint.Fragment = "", "", ""
	return Found{
		Name: node.Name, Key: node.Key.String(), Link: knockLink(endpoint.String(), node.Network, node.Key),
		Network: hex.EncodeToString(node.Network[:]), NetworkName: node.NetworkName,
	}
}
