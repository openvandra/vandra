package main

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// joinCode is the code `vandra join` printed for the Node asked to show,
// once it has.
var joinPrompt = regexp.MustCompile(`(?m)^(?:Code: (\d{6})(?:\.|\r?\n)|Sign in: (https://[^\s]+)\r?\n)`)

func codeIn(said string) (string, bool) {
	m := joinPrompt.FindStringSubmatch(said)
	if m == nil {
		return "", false
	}
	return m[1] + m[2], true
}

// joinReason is the error vandra printed, without its prefix.
func joinReason(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if line == "" {
		return "the join failed"
	}
	return strings.TrimPrefix(line, "vandra: ")
}

// validName says whether name may name a new Network: 1 to 64 bytes, no
// control characters.
func validName(name string) bool {
	if len(name) == 0 || len(name) > 64 || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if r < 0x20 || (0x7f <= r && r <= 0x9f) {
			return false
		}
	}
	return true
}
