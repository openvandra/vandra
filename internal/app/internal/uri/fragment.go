package uri

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

// fragment is a link's key=value pairs, unknown keys among them.
type fragment map[string]string

// parseFragment reads s, the text after '#': pairs joined by '&', each a
// lower-case key, '=' and a percent-encoded value. A key twice is
// malformed, as an unknown one is not.
func parseFragment(s string) (fragment, error) {
	f := fragment{}
	for pair := range strings.SplitSeq(s, "&") {
		k, v, ok := strings.Cut(pair, "=")
		if !ok || !isWord(k) || v == "" {
			return nil, ErrInvalid
		}
		if _, twice := f[k]; twice {
			return nil, ErrInvalid
		}
		value, err := url.PathUnescape(v)
		if err != nil || !utf8.ValidString(value) {
			return nil, ErrInvalid
		}
		f[k] = value
	}
	return f, nil
}

// pair is one key and value of a fragment as written.
type pair struct{ key, value string }

// formatFragment writes pairs, in their order, leaving out empty values.
func formatFragment(pairs ...pair) string {
	var b strings.Builder
	for _, p := range pairs {
		if p.value == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('&')
		}
		b.WriteString(p.key + "=" + escape(p.value))
	}
	if b.Len() == 0 {
		return ""
	}
	return "#" + b.String()
}

// escape percent-encodes all but unreserved ASCII, as both readers expect.
func escape(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if unreserved(c) {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

func unreserved(c byte) bool {
	return 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || strings.IndexByte("-._~", c) >= 0
}

// isWord says whether s is a lower-case word, as type words and fragment
// keys are.
func isWord(s string) bool {
	if s == "" || len(s) > maxAgent {
		return false
	}
	for _, c := range []byte(s) {
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}
