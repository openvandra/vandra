// Package netroute finds how this machine reaches the internet now, for
// what the Node fetches and runs to install agents: directly, or through
// the proxy its user set up. A Node started by a service manager has
// none of the proxy variables a terminal has, so it looks where the user
// sets one: the Node's environment, the login shell's and the system's
// network settings, and takes the first proxy that answers.
package netroute

import (
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/http/httpproxy"
)

// Route is how requests leave the machine: through the proxies set, or
// directly when none is.
type Route struct {
	// HTTP, HTTPS and All are proxy URLs for http, https and any request,
	// such as "http://127.0.0.1:7890" or "socks5://127.0.0.1:7891"; empty
	// for none.
	HTTP, HTTPS, All string
	// NoProxy are the hosts reached directly, comma-separated, as
	// NO_PROXY says them.
	NoProxy string
	// From says where the proxy was set, such as "the login shell".
	From string
	// Skipped say the proxies found that did not answer.
	Skipped []string
}

// Direct says r sends requests straight to their hosts.
func (r Route) Direct() bool { return r.HTTP == "" && r.HTTPS == "" && r.All == "" }

// envNames are the variables a route sets for a program, in the case
// each program reads: curl only reads http_proxy lowercase, npm and Go
// either.
var envNames = [...]string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "NO_PROXY"}

// Env are the variables that have a program, such as npm, curl or a
// vendor's installer, take r. A proxy URL may hold the user's proxy
// login, which goes to the program as the user's terminal gives it.
func (r Route) Env() []string {
	if r.Direct() {
		return nil
	}
	var out []string
	for i, v := range [...]string{r.HTTPS, r.HTTP, r.All, r.NoProxy} {
		if v != "" {
			out = append(out, envNames[i]+"="+v, strings.ToLower(envNames[i])+"="+v)
		}
	}
	return out
}

// Proxy is the proxy for req, as http.Transport.Proxy takes it.
func (r Route) Proxy(req *http.Request) (*url.URL, error) {
	if r.Direct() {
		return nil, nil
	}
	c := httpproxy.Config{HTTPProxy: first(r.HTTP, r.All), HTTPSProxy: first(r.HTTPS, r.All), NoProxy: r.NoProxy}
	return c.ProxyFunc()(req.URL)
}

// login is the login part of a URL in text, such as "user:pass@" in
// "http://user:pass@127.0.0.1:7890". A password may hold an "@"
// unescaped: the login runs to the last.
var login = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/?#\s]*@`)

// Redact is s with every URL's login taken out, and each of logins
// wherever it stands, such as for what an installer printed of the proxy
// it was given.
func Redact(s string, logins ...string) string {
	s = login.ReplaceAllString(s, "$1")
	for _, l := range logins {
		s = strings.ReplaceAll(s, l, "***")
	}
	return s
}

// Logins are the proxy logins env gives a program, as a URL holds them
// and as they read unescaped, for Redact.
func Logins(env []string) []string {
	var out []string
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		k = strings.ToUpper(k)
		if !strings.HasSuffix(k, "_PROXY") || k == "NO_PROXY" {
			continue
		}
		// A user's name alone is no secret, and too plain to replace.
		u := parse(v)
		if u == nil || u.User == nil {
			continue
		}
		pass, ok := u.User.Password()
		if !ok || pass == "" {
			continue
		}
		for _, f := range []string{u.User.String(), u.User.Username() + ":" + pass} {
			if !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	return out
}

// String says how r reaches the internet, naming a proxy by its address
// alone, never its login.
func (r Route) String() string {
	var s string
	if r.Direct() {
		s = "directly"
	} else {
		s = "through the proxy at " + Address(first(r.HTTPS, r.All, r.HTTP)) + ", from " + r.From
	}
	if len(r.Skipped) > 0 {
		s += " (" + strings.Join(r.Skipped, "; ") + ")"
	}
	return s
}

// Address is the host and port of a proxy URL, "" if it has none.
func Address(raw string) string {
	u := parse(raw)
	if u == nil {
		return ""
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// parse reads a proxy URL, one given as host:port alone as http.
func parse(raw string) *url.URL {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	return u
}

func first(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
