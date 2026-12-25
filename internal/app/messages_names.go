package app

import (
	"crypto/sha256"
	"path/filepath"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app/internal/refs"
	"github.com/openvandra/vandra/internal/app/internal/uri"
)

// Collections of the messages sessions send and receive.
const (
	messages           = "messages"
	inbox              = "inbox"
	deviceSenderPrefix = "device:"
)

// deviceSenderID is the deterministic resource id of a member device key.
func deviceSenderID(key keywire.Key) uri.ID {
	h := sha256.New()
	h.Write([]byte("vandra device sender\x00"))
	h.Write(key[:])
	var id uri.ID
	copy(id[:], h.Sum(nil))
	return id
}

// deviceMessageIDForCommand derives a deterministic message id from a device's
// command key so a resend after a timeout or crash finds the existing message
// instead of posting a second one.
func deviceMessageIDForCommand(peer keywire.Key, cmdID [16]byte) string {
	h := sha256.New()
	h.Write([]byte("vandra device message\x00"))
	h.Write(peer[:])
	h.Write(cmdID[:])
	var id uri.ID
	copy(id[:], h.Sum(nil))
	return id.String()
}

func deviceOwner(id uri.ID) string { return deviceSenderPrefix + id.String() }

func deviceOwnerID(owner string) (uri.ID, bool) {
	raw, ok := strings.CutPrefix(owner, deviceSenderPrefix)
	if !ok {
		return uri.ID{}, false
	}
	id, err := uri.ParseID(raw)
	return id, err == nil
}

// self names this Node's Network and the Node; a Node not told how to
// reach others is alone in a Network of its own.
func (a *App) self() (keywire.NetworkID, keywire.NodeID) {
	if a.Nodes == nil {
		return keywire.NetworkID{}, keywire.NodeID{}
	}
	return a.Nodes.Self()
}

// sessionURI names session id of this Node.
func (a *App) sessionURI(id string) string {
	network, node := a.self()
	s, _ := uri.ParseID(id)
	return uri.URI{Kind: uri.KindSession, Network: uri.Network(network), Node: uri.ID(node), Session: s}.String()
}

// deviceURI names member device id on this Node.
func (a *App) deviceURI(id uri.ID) string {
	network, node := a.self()
	return uri.URI{Kind: uri.KindDevice, Network: uri.Network(network), Node: uri.ID(node), Device: id}.String()
}

// messageURI names message id, which session or device owner of this Node sent.
func (a *App) messageURI(owner, id string) string {
	network, node := a.self()
	m, _ := uri.ParseID(id)
	if devID, ok := deviceOwnerID(owner); ok {
		return uri.URI{Kind: uri.KindMessage, Network: uri.Network(network), Node: uri.ID(node), Device: devID, Message: m}.String()
	}
	s, _ := uri.ParseID(owner)
	return uri.URI{Kind: uri.KindMessage, Network: uri.Network(network), Node: uri.ID(node), Session: s, Message: m}.String()
}

// nodeName is node's name in the roster, this Node's too; "" if the
// Network does not name it.
func (a *App) nodeName(node keywire.NodeID) string {
	if a.Nodes == nil {
		return ""
	}
	if _, self := a.Nodes.Self(); self == node {
		return a.Nodes.SelfName()
	}
	for _, o := range a.Nodes.Others() {
		if o.ID == node {
			return o.Name
		}
	}
	return ""
}

// sessionRef is how a tool's result offers a session for an agent to
// refer to: a reference with what the session is called now.
func sessionRef(u, title, agent, cwd, node string) string {
	project := ""
	if cwd != "" {
		project = filepath.Base(cwd)
	}
	return refs.Format(refs.Ref, map[string]string{"uri": u, "title": title, "agent": agent, "project": project, "node": node})
}

// parseIn reads u as a URI of kind in this Node's Network.
func (a *App) parseIn(u string, kind uri.Kind) (uri.URI, error) {
	p, err := uri.Parse(u)
	if err != nil {
		return p, invalid(u + ": " + err.Error())
	}
	network, _ := a.self()
	if p.Kind != kind {
		return p, invalid(u + " names no " + kindName(kind))
	}
	if p.Network != uri.Network(network) {
		return p, invalid(u + " is in another Network")
	}
	return p, nil
}

func kindName(k uri.Kind) string {
	switch k {
	case uri.KindSession:
		return "session"
	case uri.KindDevice:
		return "device"
	case uri.KindMessage:
		return "message"
	case uri.KindAgent:
		return "agent"
	}
	return "thing of that kind"
}

// local says whether p is on this Node.
func (a *App) local(p uri.URI) bool {
	_, node := a.self()
	return p.Node == uri.ID(node)
}
