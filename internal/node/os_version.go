package node

import (
	"bufio"
	"strconv"
	"strings"
)

// maxOSVersion bounds the OS version a Node reports.
const maxOSVersion = 64

// osReleaseName is the distribution and version os-release(5) text names,
// as its PRETTY_NAME, or else NAME and VERSION_ID; empty if neither.
func osReleaseName(text string) string {
	fields := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		key, value, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok || strings.HasPrefix(key, "#") {
			continue
		}
		if unquoted, err := strconv.Unquote(value); err == nil {
			value = unquoted
		} else {
			value = strings.Trim(value, `'`)
		}
		fields[key] = value
	}
	name := fields["PRETTY_NAME"]
	if name == "" {
		name = strings.TrimSpace(fields["NAME"] + " " + fields["VERSION_ID"])
	}
	return boundOSVersion(name)
}

func boundOSVersion(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if len(s) > maxOSVersion {
		s = s[:maxOSVersion]
	}
	return s
}
