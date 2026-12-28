package acpagent

import (
	"fmt"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/fakeacp"
)

// A session that fails to load is not taken for open, so that a turn on it
// loads it, and those that are taken for open stay within maxOpen.
func TestOnlySessionsThatLoadAreOpenAndThoseBounded(t *testing.T) {
	a := fake(t, fakeacp.Options{NoResume: true})
	p := a.cur.Load()
	for i := range maxOpen + 4 {
		if _, err := a.load(ctx(t), p, fmt.Sprintf("missing-%d", i), "/w", nil, nil); err == nil {
			t.Fatal("a missing session loaded")
		}
	}
	if n := len(p.open.m); n != 0 {
		t.Fatalf("%d failed loads taken for open", n)
	}
	for i := range 2 * maxOpen {
		p.open.reserve(fmt.Sprintf("s-%d", i))
	}
	if n := len(p.open.m); n > maxOpen {
		t.Fatalf("%d open past %d", n, maxOpen)
	}
}
