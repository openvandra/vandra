package node

import (
	"context"
	"encoding/hex"
	"net/url"
	"sync"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit/lan"
	"github.com/openvandra/vandra/internal/app"
)

// maxLANNodes bounds the Nodes on the local network a page is told of.
const maxLANNodes = 16

// lanSeen is what the Node last heard advertised on the local network,
// looked for again only when a page asks and what it has is old: the
// Node does not browse by itself.
type lanSeen struct {
	ctx    context.Context
	self   keywire.Key
	browse func(context.Context) ([]lan.Found, error)

	mu      sync.Mutex
	at      time.Time
	nodes   []lanNode
	looking bool
}

// lanNode is a Node on the local network as a page lists it: nothing
// secret, and the link that knocks on it from its own page, where any
// browser may.
type lanNode struct {
	Network     string `json:"network"`
	Key         string `json:"key"`
	Name        string `json:"name"`
	NetworkName string `json:"networkName,omitempty"`
	Link        string `json:"link"`
}

const (
	lanFresh = 10 * time.Second
	lanWait  = 2 * time.Second
)

func newLANSeen(ctx context.Context, self keywire.Key) *lanSeen {
	return &lanSeen{ctx: ctx, self: self, nodes: []lanNode{}, browse: func(ctx context.Context) ([]lan.Found, error) {
		return lan.Discover(ctx, lanService, lanWait)
	}}
}

// deafen has it look for nothing.
func (s *lanSeen) deafen() {
	s.browse = func(context.Context) ([]lan.Found, error) { return nil, nil }
}

// list is what was heard, setting off another look if it is old.
func (s *lanSeen) list() []lanNode {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.looking && time.Since(s.at) > lanFresh {
		s.looking = true
		go s.look()
	}
	return s.nodes
}

func (s *lanSeen) look() {
	found, _ := s.browse(s.ctx)
	nodes := make([]lanNode, 0, min(len(found), maxLANNodes))
	for _, f := range found {
		if f.Key == s.self || len(nodes) == maxLANNodes {
			continue
		}
		u, err := url.Parse(f.URL)
		if err != nil {
			continue
		}
		page := "http://" + u.Host
		link := app.InviteLink{Network: f.Network, ID: app.NewLinkID(), Key: f.Key, At: page}.Twin(page)
		if _, _, err := app.ParseInviteLink(link); err != nil {
			continue
		}
		nodes = append(nodes, lanNode{
			Network: hex.EncodeToString(f.Network[:]), Key: f.Key.String(), Name: f.Name, NetworkName: f.NetworkName, Link: link,
		})
	}
	s.mu.Lock()
	s.nodes, s.at, s.looking = nodes, time.Now(), false
	s.mu.Unlock()
}
