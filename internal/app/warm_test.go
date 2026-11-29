package app

import (
	"testing"
	"time"
)

// A Node starting reads the transcripts of the sessions changed last before
// anyone opens them.
func TestARestartedNodeIndexesRecentTranscripts(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	f.stop()
	f.restart()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.app.transcripts.mu.Lock()
		x := f.app.transcripts.indexes[sid]
		f.app.transcripts.mu.Unlock()
		if x != nil {
			x.mu.Lock()
			n := x.items
			x.mu.Unlock()
			if n > 0 {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the transcript was not indexed")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
