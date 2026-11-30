package app

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func TestRewindInvalidatesAnIndexBeingBuilt(t *testing.T) {
	for _, dropped := range []bool{false, true} {
		t.Run(fmt.Sprintf("previously-cached=%t", dropped), func(t *testing.T) {
			f := newFixture(t)
			f.agent.bind = true
			create(f)
			f.turned("discarded")
			looked, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			t.Cleanup(unblock)
			var armed, paused atomic.Bool
			tr := newTranscripts(func(ctx context.Context, id string) (SessionRef, Agent, bool, error) {
				r, agent, ok, err := f.app.lookup(ctx, id)
				if armed.Load() && paused.CompareAndSwap(false, true) {
					close(looked)
					select {
					case <-release:
					case <-ctx.Done():
						return SessionRef{}, nil, false, ctx.Err()
					}
				}
				return r, agent, ok, err
			}, embedded, newFollower())
			if dropped {
				if err := tr.warm(f.ctx, sid); err != nil {
					t.Fatal(err)
				}
				tr.forget(sid)
			}
			armed.Store(true)
			done := make(chan error, 1)
			read := func() error {
				page, err := tr.ReadLog(f.ctx, keywire.Peer{}, transcript(sid), 0, 100, 1<<20)
				if err == nil && len(page.Entries) != 0 {
					return fmt.Errorf("read %d discarded items", len(page.Entries))
				}
				return err
			}
			go func() { done <- read() }()
			select {
			case <-looked:
			case <-f.ctx.Done():
				t.Fatal(f.ctx.Err())
			}
			f.must("session.rewind", &apppb.RewindSession{SessionId: sid, Turn: turnID(1)})
			tr.moved(sid, sourceOf(transcriptRef(f.session(sid))))
			unblock()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-f.ctx.Done():
				t.Fatal(f.ctx.Err())
			}
			if err := read(); err != nil {
				t.Fatalf("cached read after rewind: %v", err)
			}
		})
	}
}
