package uri

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"testing"
)

type vector struct {
	Name, URI, Error, Kind, Canonical string
	Fields                            map[string]string
}

type twinVector struct {
	Name, Twin, Error, Page, Canonical string
}

var kinds = map[string]Kind{
	"node": KindNode, "session": KindSession, "thread": KindThread,
	"message": KindMessage, "agent": KindAgent, "project": KindProject, "event": KindEvent,
	"invite": KindInvite, "relay": KindRelay, "app": KindApp,
}

func load(t *testing.T) (cases []vector, twins []twinVector) {
	b, err := os.ReadFile("../../../../testdata/vectors/uri/uri.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []vector
		Twins []twinVector
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	return file.Cases, file.Twins
}

func wantError(t *testing.T, name, want string, err error) {
	t.Helper()
	switch want {
	case "invalid":
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want invalid", name, err)
		}
	case "unsupported":
		if !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v, want unsupported", name, err)
		}
	default:
		t.Fatalf("%s: unknown error %q", name, want)
	}
}

// fields are what an invite or relay link was read as.
func fields(l Link) map[string]string {
	f := map[string]string{}
	inv := l.Invite
	if inv.HasSecret {
		f["secret"] = Network(inv.Secret).String()
	}
	if inv.At != "" {
		f["at"] = inv.At
	}
	if inv.Via != "" {
		f["via"], f["relay"] = inv.Via, inv.Relay.String()
	}
	if inv.HasOpen {
		f["open"] = inv.Open.String()
	}
	if l.Relay != "" {
		f["relay"] = l.Relay
	}
	return f
}

func TestVectors(t *testing.T) {
	cases, _ := load(t)
	for _, c := range cases {
		l, err := ParseLink(c.URI)
		if c.Error != "" {
			wantError(t, c.Name, c.Error, err)
			continue
		}
		if err != nil || l.Kind != kinds[c.Kind] || l.String() != c.Canonical {
			t.Errorf("%s: %v kind %d, %q", c.Name, err, l.Kind, l.String())
			continue
		}
		if again, err := ParseLink(l.String()); err != nil || again != l {
			t.Errorf("%s: does not read back: %v", c.Name, err)
		}
		if got := fields(l); (l.Kind == KindInvite || l.Kind == KindRelay) && !maps.Equal(got, c.Fields) {
			t.Errorf("%s: read as %v, want %v", c.Name, got, c.Fields)
		}
		// Only a resource is one to Parse.
		u, err := Parse(c.URI)
		if l.Kind == KindInvite || l.Kind == KindRelay || l.Kind == KindApp {
			wantError(t, c.Name, "unsupported", err)
		} else if err != nil || u != l.URI {
			t.Errorf("%s: Parse read %v, %v", c.Name, u, err)
		}
		if back, page, err := ParseTwin(Twin("https://vandra.example/", c.Canonical)); err != nil || back != l || page != "https://vandra.example" {
			t.Errorf("%s: twin does not read back: %v", c.Name, err)
		}
	}
}

func TestTwinVectors(t *testing.T) {
	_, twins := load(t)
	for _, c := range twins {
		l, page, err := ParseTwin(c.Twin)
		if c.Error != "" {
			wantError(t, c.Name, c.Error, err)
			continue
		}
		if err != nil || page != c.Page || l.String() != c.Canonical {
			t.Errorf("%s: %v, page %q, %q", c.Name, err, page, l.String())
		}
	}
}

func TestNewIDsReadBack(t *testing.T) {
	a, b := NewID(), NewID()
	if a == b {
		t.Fatal("two ids drawn alike")
	}
	if got, err := ParseID(a.String()); err != nil || got != a {
		t.Fatalf("%s read back as %s, %v", a, got, err)
	}
}

func TestDeviceURIsRoundTrip(t *testing.T) {
	net := Network{1, 2, 3}
	node, dev, msg := NewID(), NewID(), NewID()
	for _, want := range []URI{
		{Kind: KindDevice, Network: net, Node: node, Device: dev},
		{Kind: KindMessage, Network: net, Node: node, Device: dev, Message: msg},
	} {
		got, err := Parse(want.String())
		if err != nil {
			t.Fatalf("Parse(%q): %v", want.String(), err)
		}
		if got != want {
			t.Fatalf("Parse(%q) = %+v, want %+v", want.String(), got, want)
		}
	}
	bad := URI{Kind: KindDevice, Network: net, Node: node, Device: dev}.String() + "/threads/" + NewID().String()
	if _, err := Parse(bad); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Parse(%q) err = %v, want ErrUnsupported", bad, err)
	}
}
