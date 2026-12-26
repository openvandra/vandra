package app

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// switchedLAN is a LAN whose API setting is on while on is.
type switchedLAN struct{ on *atomic.Bool }

func (switchedLAN) SetLAN(bool) (LANInfo, error) { return LANInfo{}, nil }
func (l switchedLAN) SetLANAPI(on bool) (LANInfo, error) {
	l.on.Store(on)
	return LANInfo{API: on}, nil
}
func (l switchedLAN) LANAPI() bool { return l.on.Load() }

// Allowed by the owner, /api and /mcp answer plain HTTP from the local
// network's addresses alone, judged by the connection's own peer and not
// by what a header claims; turned off, the next such request is refused.
func TestThePlainAPIAnswersTheLocalNetworkOnlyWhileAllowed(t *testing.T) {
	f := newFixture(t)
	on := &atomic.Bool{}
	f.app.LAN = switchedLAN{on}
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	local := []string{"192.168.1.20:5000", "10.0.0.2:1", "172.16.4.4:1", "169.254.3.3:1", "[fd00::5]:5000", "[fe80::1]:5000", "[::ffff:192.168.1.9]:1"}
	public := []string{"8.8.8.8:5000", "172.32.0.1:1", "[2001:db8::1]:5000", "100.64.0.1:1"}
	answers := func(addr string, header ...string) (int, int) {
		apiCode, _ := f.api(addr, token, "session.list", "{}", header...)
		return apiCode, f.mcp(addr, token, listTools, header...).Code
	}
	for _, addr := range local {
		if a, m := answers(addr); a != http.StatusForbidden || m != http.StatusForbidden {
			t.Errorf("off, from %s: /api %d, /mcp %d", addr, a, m)
		}
	}
	if _, err := f.app.LAN.SetLANAPI(true); err != nil {
		t.Fatal(err)
	}
	for _, addr := range local {
		if a, m := answers(addr); a != http.StatusOK || m != http.StatusOK {
			t.Errorf("on, from %s: /api %d, /mcp %d", addr, a, m)
		}
	}
	for _, addr := range public {
		if a, m := answers(addr, "X-Forwarded-For", "192.168.1.20", "X-Real-Ip", "192.168.1.20", "Forwarded", "for=192.168.1.20"); a != http.StatusForbidden || m != http.StatusForbidden {
			t.Errorf("on, from %s: /api %d, /mcp %d", addr, a, m)
		}
	}
	if _, err := f.app.LAN.SetLANAPI(false); err != nil {
		t.Fatal(err)
	}
	if a, m := answers(local[0]); a != http.StatusForbidden || m != http.StatusForbidden {
		t.Fatalf("turned off: /api %d, /mcp %d", a, m)
	}
}
