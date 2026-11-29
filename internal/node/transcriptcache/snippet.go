package transcriptcache

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// around is how many characters of context a snippet keeps on each side.
const around = 60

// snippet cuts from body the first mention of text, whatever its case,
// with some context on each side on one line. If text is not found as
// written, the start of body stands for it.
func snippet(body, text string) (before, match, after string) {
	at, n := find(body, text)
	if at < 0 {
		return "", "", oneLine(head(body, 2*around))
	}
	raw := tail(body[:at], around)
	before = oneLine(raw)
	if len(raw) < at {
		before = "…" + strings.TrimLeftFunc(before, unicode.IsSpace)
	}
	rest := body[at+n:]
	raw = head(rest, around)
	after = oneLine(raw)
	if len(raw) < len(rest) {
		after = strings.TrimRightFunc(after, unicode.IsSpace) + "…"
	}
	return before, oneLine(body[at : at+n]), after
}

// find is where in body text first appears, whatever its case, and how
// many bytes of body it takes.
func find(body, text string) (int, int) {
	if text == "" {
		return -1, 0
	}
	for i := 0; i < len(body); {
		if n := prefixFold(body[i:], text); n > 0 {
			return i, n
		}
		_, size := utf8.DecodeRuneInString(body[i:])
		i += size
	}
	return -1, 0
}

// prefixFold is how many bytes of s match text, whatever their case, or 0
// if s does not start with text.
func prefixFold(s, text string) int {
	i := 0
	for _, want := range text {
		if i >= len(s) {
			return 0
		}
		got, size := utf8.DecodeRuneInString(s[i:])
		if got != want && !foldsTo(got, want) {
			return 0
		}
		i += size
	}
	return i
}

func foldsTo(a, b rune) bool {
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}

// head is the first n characters of s; tail the last n.
func head(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

func tail(s string, n int) string {
	i := len(s)
	for ; i > 0 && n > 0; n-- {
		_, size := utf8.DecodeLastRuneInString(s[:i])
		i -= size
	}
	return s[i:]
}

// oneLine puts s on one line, each run of line breaks and tabs a space.
func oneLine(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			space = true
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	if space {
		b.WriteByte(' ')
	}
	return b.String()
}
