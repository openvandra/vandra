package plugin

import (
	"strings"
	"unicode/utf8"
)

// maxToolName bounds a tool's name as agents are offered it:
// <id>__<name>.
const maxToolName = 64

// validName reports whether s is a name to show a person: 1 to 128 bytes
// of UTF-8 with no control characters and no bidirectional formatting,
// which could make it read as another name.
func validName(s string) bool {
	if s == "" || len(s) > 128 || !utf8.ValidString(s) {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == 0x200e || r == 0x200f ||
			(r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
	})
}

// validToolName reports whether name is a tool name instance id may
// offer: [a-z0-9_], starting with a letter, with no "__", so the first
// "__" of the offered name splits it from the id, whose hyphens are
// offered as underscores; the offered name at most maxToolName.
func validToolName(id, name string) bool {
	if name == "" || name[0] < 'a' || name[0] > 'z' || strings.Contains(name, "__") {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return len(id)+2+len(name) <= maxToolName
}
