package fakeagent

import (
	"strings"
	"unicode/utf8"
)

// SayPrefix starts a prompt "say <text>" that makes the agent reply with
// text exactly, lines and all, streamed a few bytes at a time.
const SayPrefix = "say "

// sayChunk is how many bytes of a said reply stream at once: few, so a
// tag or a Markdown construct arrives cut.
const sayChunk = 7

// pieces is what a reply streams: a said text in small pieces, or else
// its words, each after a space.
func pieces(prompt, message string) []string {
	text, ok := strings.CutPrefix(prompt, SayPrefix)
	if !ok {
		words := strings.Fields(message)
		for i := 1; i < len(words); i++ {
			words[i] = " " + words[i]
		}
		return words
	}
	var out []string
	for len(text) > 0 {
		n := min(sayChunk, len(text))
		for n < len(text) && !utf8.RuneStart(text[n]) {
			n++
		}
		out = append(out, text[:n])
		text = text[n:]
	}
	return out
}
