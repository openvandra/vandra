package tail

import (
	"strings"
	"testing"
)

func TestKeepsOnlyTheEnd(t *testing.T) {
	const size = 8 << 10
	tl := New(size)
	for range 100 {
		_, _ = tl.Write([]byte(strings.Repeat("a", 1000)))
	}
	_, _ = tl.Write([]byte(strings.Repeat("b", 3*size)))
	_, _ = tl.Write([]byte("first\nhéllo\n"))
	if len(tl.buf) != size || cap(tl.buf) > 2*size {
		t.Fatalf("kept %d bytes, capacity %d", len(tl.buf), cap(tl.buf))
	}
	if got := tl.Last(5); got != "éllo" {
		t.Fatalf("last: %q", got)
	}
	if got := tl.Last(4); got != "llo" {
		t.Fatalf("last split a character: %q", got)
	}
	if got := tl.LastLine(); got != "héllo" {
		t.Fatalf("last line: %q", got)
	}
}
