package uri

import "strings"

// Link is what a vandra:// link names: a resource of a Network, an invite
// or a relay. LINKS.md beside this file is its grammar.
type Link struct {
	// Kind is the resource's kind, KindInvite, KindRelay or KindApp.
	Kind   Kind
	URI    URI
	Invite Invite
	// Relay is a relay link's wss URL.
	Relay string
}

// maxLength bounds a link of any kind.
const maxLength = 1024

// ParseLink reads s, a link in its only form. Unknown fragment keys are
// ignored; an unknown type word is ErrUnsupported.
func ParseLink(s string) (Link, error) {
	if len(s) < len(scheme) || !strings.EqualFold(s[:len(scheme)], scheme) || len(s) > maxLength {
		return Link{}, ErrInvalid
	}
	path, frag, hasFrag := strings.Cut(s[len(scheme):], "#")
	f := fragment{}
	if hasFrag {
		var err error
		if f, err = parseFragment(frag); err != nil {
			return Link{}, err
		}
	}
	// The first word names the kind of root; it is case-insensitive, as a
	// host is.
	segs := strings.Split(path, "/")
	segs[0] = strings.ToLower(segs[0])
	switch segs[0] {
	case "networks":
		if len(segs) < 2 {
			return Link{}, ErrInvalid
		}
		net, err := ParseNetwork(segs[1])
		if err != nil {
			return Link{}, ErrInvalid
		}
		if len(segs) > 2 && segs[2] == "invites" {
			if len(segs) != 4 {
				return Link{}, ErrInvalid
			}
			id, err := ParseID(segs[3])
			if err != nil {
				return Link{}, ErrInvalid
			}
			inv, err := parseInvite(net, id, f)
			return Link{Kind: KindInvite, Invite: inv}, err
		}
		u, err := parseResource(net, segs[2:])
		return Link{Kind: u.Kind, URI: u}, err
	case "app":
		if len(segs) != 1 {
			return Link{}, ErrInvalid
		}
		return Link{Kind: KindApp}, nil
	case "relays":
		if len(segs) < 2 {
			return Link{}, ErrInvalid
		}
		rest := path[len("relays/"):]
		if len(rest) > maxAddress || !relayPath.MatchString(rest) {
			return Link{}, ErrInvalid
		}
		return Link{Kind: KindRelay, Relay: "wss://" + rest}, nil
	}
	return Link{}, unknownOrInvalid(segs)
}

func (l Link) String() string {
	switch l.Kind {
	case KindInvite:
		return l.Invite.String()
	case KindRelay:
		return RelayLink(l.Relay)
	case KindApp:
		return AppLink
	}
	return l.URI.String()
}

// AppLink opens the app, at nothing in particular.
const AppLink = scheme + "app"

// RelayLink is the link offering relay, a wss URL as a relay link names.
func RelayLink(relay string) string {
	return scheme + "relays/" + strings.TrimPrefix(relay, "wss://")
}
