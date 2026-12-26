package node

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/openvandra/keywire/go"
)

type trustedPairingHosts struct {
	names    map[string]bool
	suffixes []string
	prefixes []netip.Prefix
}

func parseTrustedPairingHosts(value string) (trustedPairingHosts, error) {
	var hosts trustedPairingHosts
	if strings.TrimSpace(value) == "" {
		return hosts, nil
	}
	if len(value) > 8192 || strings.Count(value, ",") >= 64 {
		return hosts, errors.New("too many trusted pairing hosts")
	}
	hosts.names = make(map[string]bool)
	for raw := range strings.SplitSeq(value, ",") {
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
		if p, err := netip.ParsePrefix(host); err == nil {
			if p.Addr().Is4In6() && p.Bits() >= 96 {
				p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
			}
			hosts.prefixes = append(hosts.prefixes, p.Masked())
			continue
		}
		if a, err := netip.ParseAddr(host); err == nil && a.Zone() == "" {
			a = a.Unmap()
			hosts.prefixes = append(hosts.prefixes, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		name, wildcard := strings.CutPrefix(host, "*.")
		if !validPairingDomain(name) {
			return trustedPairingHosts{}, fmt.Errorf("invalid trusted pairing host %q", raw)
		}
		if wildcard {
			hosts.suffixes = append(hosts.suffixes, "."+name)
		} else {
			hosts.names[name] = true
		}
	}
	return hosts, nil
}

func validPairingDomain(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if c != '-' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
				return false
			}
		}
	}
	return true
}

func (h trustedPairingHosts) contains(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if a, err := netip.ParseAddr(host); err == nil {
		for _, p := range h.prefixes {
			if p.Contains(a.Unmap()) {
				return true
			}
		}
		return false
	}
	if h.names[host] {
		return true
	}
	for _, suffix := range h.suffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func (h trustedPairingHosts) allows(r *http.Request, probe bool) bool {
	if h.names == nil {
		return false
	}
	target, err := url.Parse("http://" + r.Host)
	if err != nil || target.Host != r.Host || target.User != nil || strings.HasSuffix(r.Host, ":") || !h.contains(target.Hostname()) {
		return false
	}
	from := r.Header.Get("Origin")
	if from == "" {
		return probe
	}
	u, err := url.Parse(from)
	if err != nil || u.User != nil || u.Path != "" || u.ForceQuery || u.RawQuery != "" ||
		strings.Contains(from, "#") || strings.HasSuffix(u.Host, ":") || (u.Scheme != "http" && u.Scheme != "https") ||
		(pairingOverHTTPS(r) && u.Scheme != "https") || !strings.EqualFold(u.Hostname(), target.Hostname()) {
		return false
	}
	port := pairingPort(u.Port(), u.Scheme)
	return port != 0 && port == pairingPort(target.Port(), u.Scheme)
}

func pairingOverHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func pairingPort(port, scheme string) uint64 {
	if port != "" {
		value, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return 0
		}
		return value
	}
	if scheme == "https" {
		return 443
	}
	return 80
}

type trustedPairingRequest struct{}
type pairingOrigin struct{}
type nodeEnrollmentOrigin struct{}

func pairingWebSocket(network *keywire.Network, local func(*http.Request) bool, trusted trustedPairingHosts) http.Handler {
	knocks := network.Knocks()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = withPairingVia(r)
		if local(r) {
			ctx := context.WithValue(r.Context(), pairingOrigin{}, r.Header.Get("Origin"))
			if pairingOverHTTPS(r) {
				ctx = context.WithValue(ctx, trustedPairingRequest{}, true)
				if r.Header.Get("Origin") == "" {
					ctx = context.WithValue(ctx, nodeEnrollmentOrigin{}, "https://"+strings.TrimSuffix(strings.ToLower(r.Host), ":443"))
				}
			}
			knocks.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if trusted.allows(r, false) {
			ctx := context.WithValue(r.Context(), trustedPairingRequest{}, true)
			ctx = context.WithValue(ctx, pairingOrigin{}, r.Header.Get("Origin"))
			knocks.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		network.ServeHTTP(w, r)
	})
}
