package uri

import (
	"net/url"
	"strings"
)

// Twin is link's https twin on page, an origin serving the web app: the
// link sits whole in the page's fragment, which no server is sent.
func Twin(page, link string) string {
	path, frag, hasFrag := strings.Cut(strings.TrimPrefix(link, scheme), "#")
	twin := strings.TrimSuffix(page, "/") + "/#/" + path
	if hasFrag {
		twin += "?" + frag
	}
	return twin
}

// maxTwin bounds a twin: a page and a link.
const maxTwin = maxAddress + maxLength

// ParseTwin reads s, a link's https twin, as Twin writes it; page is its
// origin.
func ParseTwin(s string) (link Link, page string, err error) {
	if len(s) > maxTwin {
		return Link{}, "", ErrInvalid
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" ||
		(u.Path != "" && u.Path != "/") || u.Opaque != "" {
		return Link{}, "", ErrInvalid
	}
	page = u.Scheme + "://" + u.Host
	if !baseURL.MatchString(page) {
		return Link{}, "", ErrInvalid
	}
	rest, ok := strings.CutPrefix(u.EscapedFragment(), "/")
	if !ok {
		return Link{}, "", ErrInvalid
	}
	path, frag, hasFrag := strings.Cut(rest, "?")
	vandra := scheme + path
	if hasFrag {
		vandra += "#" + frag
	}
	link, err = ParseLink(vandra)
	return link, page, err
}
