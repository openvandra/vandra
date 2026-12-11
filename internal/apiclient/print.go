package apiclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Printable is answer, JSON from the Node, as it may be printed to a
// terminal: refused unless it is JSON, and with every control or format
// character (C1 controls, bidirectional overrides) written as a \u
// escape. Valid JSON holds such characters only within strings, where the
// escape means the same.
func Printable(answer []byte) (string, error) {
	if !json.Valid(answer) {
		return "", errors.New("the Node's answer is not JSON")
	}
	var b strings.Builder
	for _, r := range string(answer) {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' || unicode.Is(unicode.Cf, r) {
			if r > 0xffff {
				hi, lo := utf16Pair(r)
				fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
				continue
			}
			fmt.Fprintf(&b, `\u%04x`, r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String(), nil
}

func utf16Pair(r rune) (rune, rune) {
	r -= 0x10000
	return 0xd800 + r>>10, 0xdc00 + r&0x3ff
}
