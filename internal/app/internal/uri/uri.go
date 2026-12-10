package uri

import (
	"errors"
	"strconv"
)

const scheme = "vandra://"

// Kind is what a URI names.
type Kind uint8

const (
	KindNode Kind = iota + 1
	KindSession
	KindDevice
	KindThread
	KindMessage
	KindAgent
	KindProject
	KindEvent
	// KindInvite, KindRelay and KindApp are links, not resources.
	KindInvite
	KindRelay
	KindApp
)

var (
	// ErrInvalid is a URI not in its only form.
	ErrInvalid = errors.New("malformed vandra URI")
	// ErrUnsupported is a well-formed link naming a kind of thing this
	// version does not know: a newer Vandra may.
	ErrUnsupported = errors.New("unsupported link type")
)

// URI names one thing of a Network. Fields beyond what Kind needs are zero.
type URI struct {
	Kind    Kind
	Network Network
	Node    ID
	// Session is a session's, or the session of a thread or message.
	Session ID
	// Device is a member device's, or the device of a message it sent.
	Device  ID
	Thread  ID
	Message ID
	Project ID
	// Agent is a kind of agent, as "codex".
	Agent string
	// Event is an event's seq in its Node's log.
	Event uint64
}

// maxAgent bounds an agent's name.
const maxAgent = 32

// Parse reads s, a link naming a resource in its only form: every
// segment, ids in full. A link of another kind is ErrUnsupported here.
func Parse(s string) (URI, error) {
	l, err := ParseLink(s)
	if err != nil {
		return URI{}, err
	}
	if l.Kind == KindInvite || l.Kind == KindRelay || l.Kind == KindApp {
		return URI{}, ErrUnsupported
	}
	return l.URI, nil
}

// parseResource reads what follows a Network.
func parseResource(net Network, segs []string) (URI, error) {
	u := URI{Network: net}
	if len(segs) == 0 || segs[0] != "nodes" {
		return URI{}, unknownOrInvalid(segs)
	}
	// Segments come in pairs of a type and an id.
	if len(segs)%2 != 0 {
		return URI{}, ErrInvalid
	}
	var err error
	if u.Node, err = ParseID(segs[1]); err != nil {
		return URI{}, ErrInvalid
	}
	u.Kind = KindNode
	segs = segs[2:]
	if len(segs) == 0 {
		return u, nil
	}
	switch segs[0] {
	case "sessions":
		if u.Session, err = ParseID(segs[1]); err != nil {
			return URI{}, ErrInvalid
		}
		u.Kind = KindSession
		return u.under(segs[2:])
	case "devices":
		if u.Device, err = ParseID(segs[1]); err != nil {
			return URI{}, ErrInvalid
		}
		u.Kind = KindDevice
		return u.underDevice(segs[2:])
	case "agents":
		if !validAgent(segs[1]) || len(segs) != 2 {
			return URI{}, ErrInvalid
		}
		u.Kind, u.Agent = KindAgent, segs[1]
	case "projects":
		if u.Project, err = ParseID(segs[1]); err != nil || len(segs) != 2 {
			return URI{}, ErrInvalid
		}
		u.Kind = KindProject
	case "events":
		seq, ok := parseSeq(segs[1])
		if !ok || len(segs) != 2 {
			return URI{}, ErrInvalid
		}
		u.Kind, u.Event = KindEvent, seq
	default:
		return URI{}, unknownOrInvalid(segs)
	}
	return u, nil
}

// under reads what follows a session.
func (u URI) under(segs []string) (URI, error) {
	if len(segs) == 0 {
		return u, nil
	}
	if len(segs) != 2 {
		return URI{}, ErrInvalid
	}
	id, err := ParseID(segs[1])
	switch segs[0] {
	case "threads":
		u.Kind, u.Thread = KindThread, id
	case "messages":
		u.Kind, u.Message = KindMessage, id
	default:
		return URI{}, unknownOrInvalid(segs)
	}
	if err != nil {
		return URI{}, ErrInvalid
	}
	return u, nil
}

// underDevice reads what follows a device.
func (u URI) underDevice(segs []string) (URI, error) {
	if len(segs) == 0 {
		return u, nil
	}
	if len(segs) != 2 {
		return URI{}, ErrInvalid
	}
	if segs[0] != "messages" {
		return URI{}, unknownOrInvalid(segs)
	}
	id, err := ParseID(segs[1])
	if err != nil {
		return URI{}, ErrInvalid
	}
	u.Kind, u.Message = KindMessage, id
	return u, nil
}

// unknownOrInvalid tells a type of thing not known apart from a malformed
// path: the first is a lower-case word.
func unknownOrInvalid(segs []string) error {
	if len(segs) == 0 || !isWord(segs[0]) {
		return ErrInvalid
	}
	for _, s := range segs[1:] {
		if s == "" {
			return ErrInvalid
		}
	}
	return ErrUnsupported
}

func validAgent(s string) bool {
	if len(s) == 0 || len(s) > maxAgent || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for _, c := range []byte(s) {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func (u URI) String() string {
	b := scheme + "networks/" + u.Network.String() + "/nodes/" + u.Node.String()
	switch u.Kind {
	case KindSession:
		return b + "/sessions/" + u.Session.String()
	case KindDevice:
		return b + "/devices/" + u.Device.String()
	case KindThread:
		return b + "/sessions/" + u.Session.String() + "/threads/" + u.Thread.String()
	case KindMessage:
		if u.Device != (ID{}) {
			return b + "/devices/" + u.Device.String() + "/messages/" + u.Message.String()
		}
		return b + "/sessions/" + u.Session.String() + "/messages/" + u.Message.String()
	case KindAgent:
		return b + "/agents/" + u.Agent
	case KindProject:
		return b + "/projects/" + u.Project.String()
	case KindEvent:
		return b + "/events/" + strconv.FormatUint(u.Event, 10)
	}
	return b
}

// parseSeq reads an event's seq: decimal digits, from 1, with no leading
// zero.
func parseSeq(s string) (uint64, bool) {
	if s == "" || s[0] < '1' || s[0] > '9' {
		return 0, false
	}
	for _, c := range []byte(s) {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil
}
