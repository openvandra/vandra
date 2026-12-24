package agentprocess

import (
	"context"
	"net"
	"testing"
	"time"
)

// A holder says how much output it replays, even none; one of an earlier
// version says nothing, and how much it replays is then not known rather
// than none.
func TestReplayLengthIsKnownOnlyWhereTheHolderSaysIt(t *testing.T) {
	for _, tc := range []struct {
		hello string
		want  int
	}{
		{`{"v":1,"pid":1,"in":0,"out":12}`, 12},
		{`{"v":1,"pid":1,"in":0,"out":0}`, 0},
		{`{"v":1,"pid":1,"in":0}`, -1},
	} {
		node, holder := net.Pipe()
		go func() { _ = writeFrame(holder, frameHello, []byte(tc.hello)) }()
		h, err := greet(node, time.Now().Add(sendTimeout))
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

// A holder of an earlier release, which does not say it takes input in
// parts, is still written to as before: a long input never reaches it in
// frames it does not know.
func TestAHolderWithoutPartsGetsWholeWriteFrames(t *testing.T) {
	for _, tc := range []struct {
		hello string
		part  bool
	}{
		{`{"v":1,"pid":1,"in":0}`, false},
		{`{"v":1,"pid":1,"in":0,"parts":true}`, true},
	} {
		node, holder := net.Pipe()
		go func() { _ = writeFrame(holder, frameHello, []byte(tc.hello)) }()
		h, err := greet(node, time.Now().Add(sendTimeout))
		if err != nil {
			t.Fatal(err)
		}
		kinds := make(chan byte, 4)
		go func() {
			for {
				kind, _, err := readFrame(holder)
				if err != nil {
					close(kinds)
					return
				}
				kinds <- kind
			}
		}()
		if err := h.WriteContext(context.Background(), make([]byte, maxChunk+1)); err != nil {
			t.Fatal(err)
		}
		if first := <-kinds; (first == frameWritePart) != tc.part {
			t.Fatalf("%s: first frame %q", tc.hello, first)
		}
		_ = holder.Close()
		h.Release()
	}
}
