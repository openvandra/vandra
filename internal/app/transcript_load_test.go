package app

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// gateAgent projects as listAgent does, but holds the line "gate" until
// open is closed.
type gateAgent struct {
	listAgent
	reached chan struct{}
	open    chan struct{}
	once    *sync.Once
}

func (a gateAgent) Project(line []byte) ([]*apppb.Item, error) {
	if string(line) == "gate" {
		a.once.Do(func() { close(a.reached) })
		<-a.open
	}
	return a.listAgent.Project(line)
}

func TestTranscriptLoadReportsReadingUntilDone(t *testing.T) {
	a := gateAgent{listAgent: listAgent{dir: t.TempDir()}, reached: make(chan struct{}), open: make(chan struct{}), once: &sync.Once{}}
	tr := newTranscripts(sessionsOf(a), embedded, newFollower())
	var started atomic.Int32
	tr.loadStarted = func() { started.Add(1) }
	// A first batch of batchLines lines is indexed before the gate holds
	// the second.
	content := strings.Repeat("a\n", batchLines) + "gate\nb\n"
	path := a.Transcript(SessionRef{ID: sid}).Path
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := tr.readLog(context.Background(), transcript(sid), 0, 1, 1<<20)
		done <- err
	}()
	<-a.reached
	if got := tr.loading(time.Now(), time.Hour); len(got) != 0 {
		t.Fatalf("shown before reading long: %v", got)
	}
	got := tr.loading(time.Now().Add(time.Hour), time.Hour)[sid]
	if got == nil || got.GetRead() != 2*batchLines || got.GetTotal() != uint64(len(content)) {
		t.Fatalf("progress %v, want %d of %d", got, 2*batchLines, len(content))
	}
	close(a.open)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := tr.loading(time.Now().Add(time.Hour), 0); len(got) != 0 {
		t.Fatalf("still loading after the refresh: %v", got)
	}
	// Nothing new to read: no refresh reports loading.
	if _, err := tr.readLog(context.Background(), transcript(sid), 0, 1, 1<<20); err != nil {
		t.Fatal(err)
	}
	if n := started.Load(); n != 1 {
		t.Fatalf("started %d times", n)
	}
}

func TestLoadFeedChangesAtMostOnceEvery(t *testing.T) {
	const every = 20 * time.Millisecond
	var reading atomic.Bool
	reading.Store(true)
	var read atomic.Uint64
	poke := make(chan struct{}, 1)
	var writes, deletes atomic.Int32
	f := loadFeed{
		every: every,
		poke:  poke,
		source: func() map[string]*apppb.TranscriptLoad {
			if !reading.Load() {
				return nil
			}
			// Further on at every look, so every look has news.
			return map[string]*apppb.TranscriptLoad{sid: {Read: read.Add(1), Total: 1 << 40}}
		},
		write: func(_ context.Context, _ map[string]*apppb.TranscriptLoad, gone []string) error {
			writes.Add(1)
			deletes.Add(int32(len(gone)))
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go f.run(ctx)
	begin := time.Now()
	for time.Since(begin) < 10*every {
		select {
		case poke <- struct{}{}:
		default:
		}
		time.Sleep(time.Millisecond)
	}
	if n, most := writes.Load(), int32(time.Since(begin)/every)+1; n == 0 || n > most {
		t.Fatalf("%d writes in %v, want 1 to %d", n, time.Since(begin), most)
	}
	reading.Store(false)
	deadline := time.Now().Add(time.Second)
	for deletes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(every)
	}
	if deletes.Load() != 1 {
		t.Fatal("the row was not taken away once the reading ended")
	}
	settled := writes.Load()
	time.Sleep(5 * every)
	if writes.Load() != settled {
		t.Fatal("wrote again with nothing to show")
	}
}
