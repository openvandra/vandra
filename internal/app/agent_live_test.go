package app

import (
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func newGate(t *testing.T) *gate {
	return &gate{dir: t.TempDir(), started: make(chan string, 1), release: make(chan error, 1), steered: make(chan string, 4)}
}

func TestAReplacedAgentFinishesItsTurnAndTheNextRunsOnTheNew(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	first := f.app.gens.currentOf("gate")
	next := newGate(t)
	f.app.offerAgent(f.ctx, Offered{ID: "gate", Name: "Gate", Agent: next}, "2222222222222222", false)
	var row apppb.Agent
	if err := proto.Unmarshal(f.rows(agents)["gate"], &row); err != nil || row.GetGeneration() != 2 || row.GetInstallation() != "2222222222222222" {
		t.Fatalf("agent row after replacing: %v %v", &row, err)
	}
	select {
	case <-first.done:
		t.Fatal("the replaced generation ended under a running turn")
	default:
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	<-first.done
	f.must("session.send", send("next"))
	select {
	case got := <-next.started:
		if got != "next" {
			t.Fatalf("new generation got %q", got)
		}
	case <-f.ctx.Done():
		t.Fatal("the next turn did not run on the new generation")
	}
	next.release <- nil
	f.waitIdle(sid)

	f.app.withdrawAgent(f.ctx, "gate")
	if _, ok := f.rows(agents)["gate"]; ok {
		t.Fatal("a withdrawn agent keeps its row")
	}
	f.reject("unavailable", "session.send", send("gone"))
}

func TestATurnAskedWhileItsAgentIsHeldWaitsAndThenRuns(t *testing.T) {
	f := newFixture(t)
	create(f)
	_, release, err := f.app.holdAgent("gate")
	if err != nil {
		t.Fatal(err)
	}
	f.must("session.send", send("held"))
	select {
	case <-f.agent.started:
		t.Fatal("a turn started while its agent was held")
	case <-time.After(50 * time.Millisecond):
	}
	release()
	f.started("held")
	f.agent.release <- nil
	f.waitIdle(sid)
}

// A transcript read through a generation since replaced is read again
// through the new one: the old one's plugin may have stopped.
func TestATranscriptIsReadThroughTheAgentInUse(t *testing.T) {
	f := newFixture(t)
	create(f)
	x, err := f.app.transcripts.index(f.ctx, sid)
	if err != nil || x == nil || x.agent != Agent(f.agent) {
		t.Fatalf("indexed through %v: %v", x, err)
	}
	next := newGate(t)
	f.app.offerAgent(f.ctx, Offered{ID: "gate", Name: "Gate", Agent: next}, "2222222222222222", false)
	if x, err = f.app.transcripts.index(f.ctx, sid); err != nil || x == nil || x.agent != Agent(next) {
		t.Fatalf("after replacing, indexed through %v: %v", x, err)
	}
}
