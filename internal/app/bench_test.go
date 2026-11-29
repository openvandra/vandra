package app

import (
	"context"
	"os"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// streamer emits n partials of one reply, each 32 bytes longer.
type streamer struct {
	listAgent
	n    int
	done chan struct{}
}

func (s *streamer) Turn(ctx context.Context, _ SessionRef, _ Prompt, out Output) error {
	defer close(s.done)
	it := &apppb.Item{Id: "r"}
	text := make([]byte, 0, 32*s.n)
	for range s.n {
		text = append(text, "0123456789abcdef0123456789abcdef"...)
		it.Kind = &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: string(text[len(text)-min(len(text), 4096):])}}
		if err := out.Live(Live{Item: it}); err != nil {
			return err
		}
	}
	return nil
}

// BenchmarkStreamDelta measures the Node's cost per streamed delta of an
// agent reply: a live row write and a transcript check.
func BenchmarkStreamDelta(b *testing.B) {
	ctx := b.Context()
	s := &streamer{listAgent: listAgent{dir: b.TempDir()}, n: b.N, done: make(chan struct{})}
	if err := os.WriteFile(s.Transcript(SessionRef{ID: sid}).Path, []byte("a\nb\n"), 0o600); err != nil {
		b.Fatal(err)
	}
	a := New(Offered{ID: "gate", Name: "Gate", Agent: s})
	srv := openState(a, memStore())
	go func() { _ = a.Run(ctx) }()
	if err := srv.Update(ctx, func(tx state.Tx) error {
		return startWith(tx, &apppb.Session{Id: sid, Agent: "gate"}, &apppb.QueuedMessage{Text: "go"})
	}); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	a.touch(sid)
	<-s.done
}
