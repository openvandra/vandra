package plugin

// maxIDLen keeps a plugin id short enough to prefix tool names.
const maxIDLen = 48

// reservedIDs are names a plugin may not take: the kernel's default
// router and the kernel's tool prefixes. Shipped ids are reserved too,
// for every plugin but the shipped one itself (see Shipped).
var reservedIDs = map[string]bool{
	"idle-compact": true,
	"manual":       true,
	"session":      true, "message": true, "turn": true, "request": true,
	"prompt": true, "file": true, "browser": true, "watch": true,
	"plugin": true, "token": true, "device": true, "node": true,
	"network": true,
}

// ValidID reports whether id has the form of a plugin id: lowercase
// letters, digits and single hyphens, starting with a letter and not
// ending with a hyphen, so a hyphen maps to an underscore unambiguously
// in tool names. It says nothing of whether id is reserved.
func ValidID(id string) bool {
	if len(id) == 0 || len(id) > maxIDLen || id[0] < 'a' || id[0] > 'z' || id[len(id)-1] == '-' {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' && id[i-1] != '-':
		default:
			return false
		}
	}
	return true
}
