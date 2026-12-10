package netroute

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// A Node a service manager started has no proxy variable: a proxy the
// user set elsewhere is found, one that does not answer is passed over,
// and none leaves requests going directly.
func TestDetectTakesTheFirstProxyThatAnswers(t *testing.T) {
	listening := map[string]bool{"127.0.0.1:7890": true}
	d := &Detector{
		Getenv: func(k string) string {
			if k == "https_proxy" {
				return "http://user:secret@127.0.0.1:9999"
			}
			return ""
		},
		Login: func(context.Context) map[string]string { return nil },
		System: func(context.Context) (Route, bool) {
			return fromScutil("<dictionary> {\n  HTTPSEnable : 1\n  HTTPSPort : 7890\n  HTTPSProxy : 127.0.0.1\n}\n")
		},
		Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			if !listening[addr] {
				return nil, errors.New("refused")
			}
			c, s := net.Pipe()
			_ = s.Close()
			return c, nil
		},
	}
	r := d.Route(context.Background())
	if r.HTTPS != "http://127.0.0.1:7890" || r.From != "macOS's network settings" {
		t.Fatalf("route %+v", r)
	}
	s := r.String()
	if !strings.Contains(s, "127.0.0.1:9999") || !strings.Contains(s, "does not answer") || strings.Contains(s, "secret") {
		t.Fatalf("said %q", s)
	}

	delete(listening, "127.0.0.1:7890")
	d.Forget()
	if r := d.Route(context.Background()); !r.Direct() || r.Env() != nil {
		t.Fatalf("with no proxy answering: %+v", r)
	}
}

func TestRouteGivesProgramsBothCasesAndKeepsExceptionsDirect(t *testing.T) {
	r := Route{HTTPS: "http://127.0.0.1:7890", NoProxy: "localhost,.corp.example"}
	env := r.Env()
	for _, want := range []string{"HTTPS_PROXY=http://127.0.0.1:7890", "https_proxy=http://127.0.0.1:7890", "no_proxy=localhost,.corp.example"} {
		if !slices.Contains(env, want) {
			t.Fatalf("env %q lacks %q", env, want)
		}
	}
	for url, proxied := range map[string]bool{"https://registry.npmjs.org/x": true, "https://git.corp.example/x": false} {
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		p, err := r.Proxy(req)
		if err != nil || (p != nil) != proxied {
			t.Fatalf("%s: proxy %v, %v", url, p, err)
		}
	}
}

func TestSystemSettingsAreRead(t *testing.T) {
	r, ok := fromScutil(`<dictionary> {
  ExceptionsList : <array> {
    0 : localhost
    1 : <local>
    2 : *.example
  }
  HTTPEnable : 0
  HTTPSEnable : 0
  SOCKSEnable : 1
  SOCKSPort : 7891
  SOCKSProxy : 127.0.0.1
}`)
	if !ok || r.All != "socks5://127.0.0.1:7891" || r.HTTPS != "" || r.NoProxy != "localhost,*.example" {
		t.Fatalf("scutil: %+v", r)
	}
	if _, ok := fromScutil("<dictionary> {\n  HTTPSEnable : 0\n  HTTPSProxy : 127.0.0.1\n}"); ok {
		t.Fatal("a proxy turned off was taken")
	}
	r, ok = fromWindows(true, "http=127.0.0.1:8080;https=127.0.0.1:8443", "<local>;*.example")
	if !ok || r.HTTP != "http://127.0.0.1:8080" || r.HTTPS != "http://127.0.0.1:8443" || r.NoProxy != "*.example" {
		t.Fatalf("windows: %+v", r)
	}
	if r, _ := fromWindows(true, "127.0.0.1:7890", ""); r.HTTPS != "http://127.0.0.1:7890" {
		t.Fatalf("windows one for all: %+v", r)
	}
}

// A proxy URL may hold the user's proxy login, which nothing said of a
// route carries, even when the URL is malformed.
func TestAProxyLoginIsNeverSaid(t *testing.T) {
	malformed := &Detector{Getenv: func(k string) string {
		if k == "HTTPS_PROXY" {
			return "http://user:secret@127.0.0.1:7890/%zz"
		}
		return ""
	}}
	found := malformed.Route(context.Background())
	good := Route{HTTPS: "http://user:secret@127.0.0.1:7890", From: "the login shell"}
	for _, s := range []string{found.String(), good.String()} {
		if strings.Contains(s, "secret") {
			t.Fatalf("said %q", s)
		}
	}
	logins := Logins([]string{"https_proxy=http://u:p%40ss@127.0.0.1:7890", "HTTP_PROXY=http://plain@127.0.0.1:7890", "NO_PROXY=a:b@c"})
	if !slices.Equal(logins, []string{"u:p%40ss", "u:p@ss"}) {
		t.Fatalf("logins %q", logins)
	}
	said := Redact("curl: (56) CONNECT to https://user:p@ss@127.0.0.1:7890/x failed; HTTPS_PROXY=socks5://u:secret@[::1]:1080 · see https://example.com/a@b")
	if strings.Contains(said, "secret") || strings.Contains(said, "p@ss") || !strings.Contains(said, "https://127.0.0.1:7890/x") || !strings.Contains(said, "https://example.com/a@b") {
		t.Fatalf("redacted %q", said)
	}
}

// A route found while its caller gave up is not kept: the proxy may only
// have been cut short. One whose http proxy does not answer is passed
// over even when its https proxy does.
func TestARouteFoundCutShortIsNotKept(t *testing.T) {
	proxies := map[string]string{"HTTPS_PROXY": "http://127.0.0.1:7890"}
	listening := map[string]bool{"127.0.0.1:7890": true}
	d := &Detector{
		Getenv: func(k string) string { return proxies[k] },
		Dial: func(ctx context.Context, _, addr string) (net.Conn, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !listening[addr] {
				return nil, errors.New("refused")
			}
			c, s := net.Pipe()
			_ = s.Close()
			return c, nil
		},
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if r := d.Route(cancelled); !r.Direct() {
		t.Fatalf("cut short: %+v", r)
	}
	if r := d.Route(context.Background()); r.HTTPS != "http://127.0.0.1:7890" {
		t.Fatalf("after a cut-short probe: %+v", r)
	}

	proxies["HTTP_PROXY"] = "http://127.0.0.1:7891"
	d.Forget()
	if r := d.Route(context.Background()); !r.Direct() || !strings.Contains(r.String(), "does not answer") {
		t.Fatalf("with the http proxy down: %+v", r)
	}
}
