package provideregress

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

var ErrDestination = errors.New("invalid provider destination")

var dnsProfile = idna.New(idna.MapForLookup(), idna.StrictDomainName(true), idna.BidiRule())

type Destination struct {
	base     url.URL
	local    bool
	loopback bool
}

func Parse(raw string, local, cleartext bool) (Destination, error) {
	if len(raw) > 512 || strings.ContainsAny(raw, "?#") || !utf8.ValidString(raw) || strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return Destination{}, ErrDestination
	}
	_, rest, ok := strings.Cut(raw, "://")
	authority, _, _ := strings.Cut(rest, "/")
	if !ok || strings.Contains(authority, "%") {
		return Destination{}, ErrDestination
	}
	base, err := url.Parse(raw)
	if err != nil || base.User != nil || base.Host == "" || strings.HasSuffix(base.Host, ":") || !validPath(base) {
		return Destination{}, ErrDestination
	}
	host := base.Hostname()
	loopback := false
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || host != ip.String() || ip.Is6() != strings.HasPrefix(base.Host, "[") {
			return Destination{}, ErrDestination
		}
		loopback = ip.IsLoopback() && !ip.Is4In6()
	} else {
		ascii, err := dnsProfile.ToASCII(host)
		host = strings.ToLower(ascii)
		if err != nil || strings.HasPrefix(base.Host, "[") || !validDNSName(host) {
			return Destination{}, ErrDestination
		}
		loopback = host == "localhost"
	}
	port := base.Port()
	defaultPort := "443"
	if base.Scheme == "http" && local && (loopback || cleartext) {
		defaultPort = "80"
	} else if base.Scheme != "https" {
		return Destination{}, ErrDestination
	}
	if port == "" {
		port = defaultPort
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 || strconv.FormatUint(number, 10) != port {
		return Destination{}, ErrDestination
	}
	base.Host = net.JoinHostPort(host, port)
	if len(base.String()) > 512 {
		return Destination{}, ErrDestination
	}
	return Destination{base: *base, local: local, loopback: loopback}, nil
}

func validDNSName(host string) bool {
	if len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' ||
			strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			return false
		}
	}
	// Reject alternate IPv4 spellings after IDNA mapping.
	last := labels[len(labels)-1]
	if hex, ok := strings.CutPrefix(last, "0x"); ok {
		return strings.Trim(hex, "0123456789abcdef") != ""
	}
	return strings.Trim(last, "0123456789") != ""
}

func validPath(base *url.URL) bool {
	if base.Path == "" {
		return true
	}
	if !utf8.ValidString(base.Path) || strings.ContainsAny(base.Path, `\;%`) || strings.IndexFunc(base.Path, unicode.IsControl) >= 0 ||
		base.RawPath != "" && base.RawPath != base.EscapedPath() {
		return false
	}
	escaped := strings.ToLower(base.EscapedPath())
	if strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%2e") {
		return false
	}
	for _, part := range strings.Split(strings.TrimPrefix(base.Path, "/"), "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func (approved Destination) Allows(candidate Destination) bool {
	base, target := approved.base, candidate.base
	return base.Host != "" && base.Scheme == target.Scheme && base.Host == target.Host &&
		approved.local == candidate.local && (target.Path == base.Path || strings.HasPrefix(target.Path, base.Path+"/"))
}
