package agentprocess

import (
	"net"
	"testing"
)

// A holder says how much output it replays, even none; one of an earlier
// version says nothing, and how much it replays is then not known rather
// than none.
func TestReplayLengthIsKnownOnlyWhereTheHolderSaysIt(t *testing.T) {
	for _, tc := range []struct {
		hello string
		want  int
	}{
		{`{"v":2,"pid":1,"in":0,"out":12}`, 12},
		{`{"v":2,"pid":1,"in":0,"out":0}`, 0},
		{`{"v":2,"pid":1,"in":0}`, -1},
	} {
		node, holder := net.Pipe()
		go func() { _ = writeFrame(holder, frameHello, []byte(tc.hello)) }()
		h, err := greet(node)
		if err != nil {
			t.Fatal(err)
		}
		if h.Replay != tc.want {
			t.Fatalf("%s: replay %d, want %d", tc.hello, h.Replay, tc.want)
		}
		_ = holder.Close()
		h.Release()
	}
}
