package node

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go"
)

// A request to be let in is logged with where it came from, and nothing
// it brought to prove itself.
func TestPairingAskedLogsTheWayNotSecrets(t *testing.T) {
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, nil))
	key := keywire.Key{0xab, 0xcd, 0xef}
	asked := func(ctx context.Context, p keywire.Pairing) string {
		out.Reset()
		p.Key = key
		p.Code = "123456"
		logPairingAsked(ctx, log, p)
		return out.String()
	}
	via := func(remote, origin string) context.Context {
		r := httptest.NewRequest("GET", "http://127.0.0.1:7878/ws", nil)
		r.RemoteAddr = remote
		r.Header.Set("Origin", origin)
		return withPairingVia(r).Context()
	}
	device := keywire.PairRequest{Kind: keywire.PairDevice, Name: "Phone\x1b[2J", Data: encodePairData(pairData{Password: "hunter2", OS: "ios"})}
	for _, c := range []struct {
		ctx  context.Context
		p    keywire.Pairing
		want []string
	}{
		{via("127.0.0.1:5000", "https://app.vandra.live"), keywire.Pairing{Method: keywire.PairKnock, Request: device},
			[]string{"level=INFO", "kind=device", `method="knock with password"`, "name=Phone?[2J", "via=loopback", "origin=https://app.vandra.live"}},
		{via("192.168.1.20:5000", ""), keywire.Pairing{Method: keywire.PairInvite, Request: keywire.PairRequest{Kind: keywire.PairNode, Name: "desk"}},
			[]string{"kind=node", "method=invite", "name=desk", `via="local network"`}},
		{context.Background(), keywire.Pairing{Method: keywire.PairKnock, Relayed: true, Request: device},
			[]string{"via=relay"}},
	} {
		line := asked(c.ctx, c.p)
		for _, want := range c.want {
			if !strings.Contains(line, want) {
				t.Errorf("log %q lacks %q", line, want)
			}
		}
		for _, secret := range []string{"hunter2", "123456", key.String()[:6], "\x1b"} {
			if strings.Contains(line, secret) {
				t.Errorf("log %q has %q", line, secret)
			}
		}
	}
}
