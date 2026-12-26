package app

import (
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

// selfID is this Node's id as its URIs carry it, as a token's scope names
// a Node.
func (a *App) selfID() string {
	_, node := a.self()
	return uri.ID(node).String()
}

// nodeURIOf is the vandra: URI of node.
func (a *App) nodeURIOf(node keywire.NodeID) string {
	network, _ := a.self()
	return uri.URI{Kind: uri.KindNode, Network: uri.Network(network), Node: uri.ID(node)}.String()
}

// nodeOfID is the Node a scope names by id.
func nodeOfID(id string) (keywire.NodeID, bool) {
	n, err := uri.ParseID(id)
	return keywire.NodeID(n), err == nil
}

// scopeNode is the Node scope names, if it names one: a Node's, a
// project's or a session's.
func (a *App) scopeNode(scope *apppb.TokenScope) (keywire.NodeID, bool) {
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Node:
		return nodeOfID(k.Node.GetNode())
	case *apppb.TokenScope_Project:
		return nodeOfID(k.Project.GetNode())
	case *apppb.TokenScope_Session:
		p, err := a.parseIn(k.Session, uri.KindSession)
		return keywire.NodeID(p.Node), err == nil
	}
	return keywire.NodeID{}, false
}

// tokenNode is the Node a token's call names by name, id or URI, or else
// its scope's Node, or else this one.
func (a *App) tokenNode(scope *apppb.TokenScope, named string) (keywire.NodeID, error) {
	if named != "" {
		if strings.HasPrefix(named, "vandra:") {
			p, err := a.parseIn(named, uri.KindNode)
			return keywire.NodeID(p.Node), err
		}
		if a.Nodes != nil && strings.EqualFold(named, a.Nodes.SelfName()) {
			_, self := a.self()
			return self, nil
		}
		n, err := a.nodeNamed(named)
		// A Node is named too by its id, as its URIs carry it.
		if id, ok := nodeOfID(named); err != nil && ok && a.inNetwork(id) {
			return id, nil
		}
		return n, err
	}
	if n, ok := a.scopeNode(scope); ok {
		return n, nil
	}
	_, self := a.self()
	return self, nil
}

// inNetwork says whether node is this one or another of the Network.
func (a *App) inNetwork(node keywire.NodeID) bool {
	if a.isSelf(node) {
		return true
	}
	if a.Nodes == nil {
		return false
	}
	for _, o := range a.Nodes.Others() {
		if o.ID == node {
			return true
		}
	}
	return false
}

// isSelf says whether node is this one.
func (a *App) isSelf(node keywire.NodeID) bool {
	_, self := a.self()
	return node == self
}
