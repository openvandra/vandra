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

type Destination struct {
	base     url.URL
	local    bool
	loopback bool
}

func Parse(raw string, local, cleartext bool) (Destination, error) {
	if len(raw) > 512 || strings.ContainsAny(raw, "?#") || !utf8.ValidString(raw) || strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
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
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil || len(ascii) > 253 || strings.HasPrefix(base.Host, "[") || strings.Trim(ascii, "0123456789.") == "" {
			return Destination{}, ErrDestination
		}
		for _, label := range strings.Split(ascii, ".") {
			if len(label) == 0 || len(label) > 63 {
				return Destination{}, ErrDestination
			}
		}
		host = strings.ToLower(ascii)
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
