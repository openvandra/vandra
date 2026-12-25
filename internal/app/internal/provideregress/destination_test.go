package provideregress

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/provider"
)

func TestDestination(t *testing.T) {
	approved, err := Parse("https://BÜCHER.example/v1", false, false)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := approved.Digest(provider.EndpointModels())
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1", "/v1/models", "/v1x", "/v2"} {
		candidate, err := Parse("https://xn--bcher-kva.example:443"+path, false, false)
		if err != nil || approved.Allows(candidate) != (path == "/v1" || path == "/v1/models") {
			t.Errorf("unexpected match for %s: %v", path, err)
		}
		if got, err := candidate.Digest(provider.EndpointModels()); err != nil || (got == digest) != (path == "/v1") {
			t.Errorf("unexpected digest for %s: %v", path, err)
		}
	}
	other, err := Parse("https://xn--bcher-kva.example:8443/v1", false, false)
	if err != nil || approved.Allows(other) {
		t.Fatal("port did not constrain origin")
	}
	for _, invalid := range []string{
		"name.", "a..b", "user@name", "name?", "name#", "name:", "name:65536",
		"name/", "name/a//b", "name/..", "name/%2E%2e", "name/%2f", "name/%25",
		"name/%5C", `name/a\b`, "name/a;b", "name/%00", "name/a b", "name/%2f a",
		"[fe80::1%25eth0]", "127.1", strings.Repeat("a", 513),
		"example%2ecom", "127%2e0%2e0%2e1", "example.com%20", "b%C3%BCcher.example",
		"example.com;evil", "-bad-.example", "a_b.example", "-bad.example", "bad-.example",
		"0x7f000001", "0x7f.0.0.1", "127.0.0.0x1", "host.0XFF", "host.123", "host.１２３",
	} {
		if _, err := Parse("https://"+invalid, false, false); err != ErrDestination {
			t.Errorf("accepted %q", invalid)
		}
	}
}

func TestDestinationRechecksDNS(t *testing.T) {
	dest, err := Parse("https://provider.example", true, false)
	if err != nil {
		t.Fatal(err)
	}
	answer := netip.MustParseAddr("8.8.8.8")
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{answer}, nil
	}
	pinned, err := dest.resolve(t.Context(), lookup, false)
	if err != nil || pinned != answer {
		t.Fatal("public answer was not pinned")
	}
	answer = netip.MustParseAddr("::ffff:8.8.8.8")
	if ip, err := dest.resolve(t.Context(), lookup, false); err != nil || ip != pinned {
		t.Fatal("mapped address did not pin IPv4")
	}
	answer = netip.IPv6Loopback()
	if _, err := dest.resolve(t.Context(), lookup, false); err != ErrDestination {
		t.Fatal("reused approval after DNS changed to loopback")
	}
	answer = netip.MustParseAddr("169.254.169.254")
	if _, err := dest.resolve(t.Context(), lookup, true); err != ErrDestination {
		t.Fatal("private grant admitted link-local address")
	}
}

func TestAddressPolicy(t *testing.T) {
	for want, cases := range map[addressClass][]string{
		public:  {"8.8.8.8", "2001:4860::1", "64:ff9b::808:808"},
		private: {"::ffff:127.0.0.1", "100.64.0.1", "::1", "fc00::1", "2002:c0a8:101::", "2001:0:808:808::f5ff:fffe"},
		forbidden: {
			"169.254.169.254", "198.18.0.1", "64:ff9b::a9fe:a9fe", "::", "fe80::1", "2001:db8::1", "224.0.0.1",
			"64:ff9b:1:a00:0:100::", "64:ff9b:1:808:8:800::", // /48
			"64:ff9b:1:8a9:fe:a9fe::",       // /56
			"64:ff9b:1:808:a9:fea9:fe00:0",  // /64
			"64:ff9b:1:808:8:800:a9fe:a9fe", // /96
		},
	} {
		for _, value := range cases {
			if got := classify(netip.MustParseAddr(value)); got != want {
				t.Errorf("%s: got %v, want %v", value, got, want)
			}
		}
	}
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("::ffff:127.0.0.1")}, nil
	}
	for _, scheme := range []string{"http", "https"} {
		dest, err := Parse(scheme+"://provider.example", true, true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dest.resolve(t.Context(), lookup, false); err != ErrDestination {
			t.Fatal("accepted mixed addresses without a grant")
		}
		if _, err := dest.resolve(t.Context(), lookup, true); (err == nil) != (scheme == "https") {
			t.Fatal("unexpected cleartext policy")
		}
	}
	local, err := Parse("http://localhost", true, false)
	if err != nil || local.Check(t.Context(), false) == nil {
		t.Fatal("loopback requires private access")
	}
	if ip, err := local.resolve(t.Context(), nil, true); err != nil || !ip.IsLoopback() {
		t.Fatal("localhost must stay on loopback")
	}
}
