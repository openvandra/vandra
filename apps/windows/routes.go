package main

import (
	"net/url"
	"regexp"
	"strings"
)

// noticeRoute is a route of the web client a notice may open: a
// conversation's, on this Node or, by its key's start, on another.
var noticeRoute = regexp.MustCompile(`^#/(n/[0-9a-f]{12}/)?c/[a-z2-7]{26}$`)

func isRoute(s string) bool { return noticeRoute.MatchString(s) }

// openRoute is the web app's route for a vandra:// link the app was
// opened with: the link as it is, in #/open/, for the page to read, or ""
// for any other link. The app reads nothing of it, so a new kind of link
// needs no new app.
func openRoute(link string) string {
	if len(link) > 4096 || len(link) < len("vandra:") || !strings.EqualFold(link[:len("vandra:")], "vandra:") {
		return ""
	}
	return "#/open/" + escapeUnreserved(link)
}

// Everything but unreserved ASCII is escaped: the route goes into the
// page's address and nothing else.
func escapeUnreserved(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || strings.IndexByte("-._~", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// sameOrigin says whether address is on origin, a scheme://host[:port].
func sameOrigin(address, origin string) bool {
	a, err := url.Parse(address)
	if err != nil {
		return false
	}
	o, err := url.Parse(origin)
	if err != nil || o.Host == "" {
		return false
	}
	return strings.EqualFold(a.Scheme, o.Scheme) && strings.EqualFold(a.Host, o.Host)
}

// external says whether address is one the system's browser or mail app
// should open, rather than nothing.
func external(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host != ""
	case "mailto":
		return true
	}
	return false
}

// pageBlob allows the Node page's own download URLs through navigation.
func pageBlob(address, origin string) bool {
	inner, ok := strings.CutPrefix(address, "blob:")
	return ok && origin != "" && sameOrigin(inner, origin)
}
