package uri

import "regexp"

// A host is a lower-case name or IPv4 address, or an IPv6 address in
// brackets, with an optional port; a path is non-empty segments of
// unreserved ASCII, without "." or "..". The TypeScript reader has the
// very same expressions.
const (
	hostPort = `(?:[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?|\[[0-9a-f:.]+\])(?::[1-9][0-9]{0,4})?`
	segments = `(?:/(?:[A-Za-z0-9_~-][A-Za-z0-9._~-]*|\.[A-Za-z0-9_~-][A-Za-z0-9._~-]*|\.\.[A-Za-z0-9._~-]+))*`
)

var (
	// baseURL is an invite's at: where the Node's page is.
	baseURL = regexp.MustCompile(`^https?://` + hostPort + `$`)
	// relayURL is an invite's via.
	relayURL = regexp.MustCompile(`^wss?://` + hostPort + segments + `/?$`)
	// relayPath is a relay link's path, the relay's wss URL without its
	// scheme.
	relayPath = regexp.MustCompile(`^` + hostPort + segments + `$`)
)

// maxAddress bounds an address a link carries.
const maxAddress = 200
