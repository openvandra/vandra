package transcriptcache

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/fakeagent"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Recreate the v16 schema with the index and usage rows of an earlier run.
func downgradeCache(t *testing.T, x *Cache) {
	t.Helper()
	if _, err := x.w.Exec(`ALTER TABLE transcript_usage DROP COLUMN through;
		ALTER TABLE transcript_usage DROP COLUMN window;
		UPDATE transcripts SET format = 5;
		PRAGMA user_version = 16`); err != nil {
		t.Fatal(err)
	}
}

func reopenCache(t *testing.T, x *Cache, path string) *Cache {
	t.Helper()
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	return next
}

type interruptReplay struct {
	*Cache
	stop context.CancelFunc
}

func (x interruptReplay) Save(key string, from int, h app.TranscriptHead, marks []app.TranscriptMark, usage map[int]app.Usage) error {
	err := x.Cache.Save(key, from, h, marks, usage)
	if err == nil && h.Reindex && h.Items > 0 {
		x.stop()
	}
	return err
}

// A cold rebuild after growth would choose another cut and lose the
// endpoint turn covering a request reported simply as Anthropic.
func TestLongTranscriptKeepsEndpointTurnAcrossV16Upgrade(t *testing.T) {
	t.Run("alreadyTailed", func(t *testing.T) { testUpgradeGrowth(t, 550, false) })
	t.Run("crossesThreshold", func(t *testing.T) { testUpgradeGrowth(t, 511, false) })
	t.Run("changedProbe", func(t *testing.T) { testUpgradeGrowth(t, 511, true) })
}

func testUpgradeGrowth(t *testing.T, lines int, rewrite bool) {
	const id = "sessionaaaaaaaaaaaaaaaaaaa"
	agent := fakeagent.Agent{Dir: t.TempDir()}
	path := agent.TranscriptPath(app.SessionRef{ID: id})
	var data strings.Builder
	padding := strings.Repeat("x", 32<<10)
	for i := range lines {
		fmt.Fprintf(&data, "{\"role\":\"user\",\"id\":\"u%d\",\"padding\":\"%s\"}\n", i, padding)
	}
	data.WriteString(`{"role":"agent","id":"reply","usage":{"model":"claude-sonnet-5-5","input":1000000,"output":10,"at":"2026-12-01T00:00:00Z"}}` + "\n")
	if err := os.WriteFile(path, []byte(data.String()), 0600); err != nil {
		t.Fatal(err)
	}
	cache, dbPath := open(t)
	store, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	run := func(want uint64) (*state.State, *apppb.TurnScan, *apppb.TurnUsage) {
		t.Helper()
		a := app.New(app.Offered{ID: "fake", Name: "Fake", Agent: agent})
		c, stop := context.WithCancel(ctx)
		defer stop()
		a.TranscriptIndex = cache
		// A zero target stops the app at the first committed replay chunk.
		if want == 0 {
			a.TranscriptIndex = interruptReplay{cache, stop}
		}
		srv, err := state.Open(ctx, state.Options{Store: store, Limits: app.Limits(), QueryTimeout: app.QueryTimeout, Collections: a.Collections(), Feeds: a.Feeds(), Authorize: a.Authorize})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Register(srv); err != nil {
			t.Fatal(err)
		}
		if err := srv.Update(ctx, func(tx state.Tx) error {
			b, err := proto.Marshal(&apppb.Session{Id: id, Agent: "fake", Native: id, Cwd: agent.Dir})
			if err != nil {
				return err
			}
			return tx.Put("sessions", id, b)
		}); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- a.Run(c) }()
		defer func() {
			stop()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Errorf("shutdown: %v", err)
			}
		}()
		if want == 0 {
			<-c.Done()
			if ctx.Err() != nil {
				t.Fatal("no replay checkpoint")
			}
			return srv, nil, nil
		}
		for {
			scan, sum := &apppb.TurnScan{}, &apppb.ModelCalls{}
			if err := srv.Update(ctx, func(tx state.Tx) error {
				for _, row := range []struct {
					name, key string
					dst       proto.Message
				}{
					{"turnscans", id, scan}, {"model-calls/" + id, "sum", sum},
				} {
					b, ok, err := tx.Get(row.name, row.key)
					if err != nil || !ok {
						return err
					}
					if err := proto.Unmarshal(b, row.dst); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if len(scan.Pricing) > 0 && scan.Scanned >= want && sum.GetUsage().GetRequests() == 1 {
				return srv, scan, sum.Usage
			}
			select {
			case <-ctx.Done():
				t.Fatalf("scan timed out: %v %v", scan, sum)
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	srv, scan, initial := run(1)
	if initial.Cost <= 0 || scan.Scanned < uint64(lines+2) || (scan.Scanned > uint64(lines+2)) != (data.Len() >= 16<<20) {
		t.Fatalf("missing public price or tail: %v %v", initial, scan)
	}
	relay := &apppb.Provider{Id: "relay", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target: &apppb.ProviderTarget{Target: &apppb.ProviderTarget_Manual{Manual: &apppb.ManualTarget{BaseUrl: "https://relay.example/"}}}}
	turn := &apppb.Turn{Id: "0000000000000001", Epoch: scan.Epoch, Start: scan.Scanned - 2, End: proto.Uint64(scan.Scanned), Provider: proto.String("relay"),
		Outcome: &apppb.TurnOutcome{Status: apppb.TurnStatus_TURN_STATUS_COMPLETED}}
	scan.Pricing, scan.Owner = nil, turn.Id
	if err := srv.Update(ctx, func(tx state.Tx) error {
		b, err := proto.Marshal(relay)
		if err != nil {
			return err
		}
		if err := tx.Put("providers", relay.Id, b); err != nil {
			return err
		}
		b, err = proto.Marshal(turn)
		if err != nil {
			return err
		}
		if err := tx.Put("turns/"+id, turn.Id, b); err != nil {
			return err
		}
		b, err = proto.Marshal(scan)
		if err != nil {
			return err
		}
		return tx.Put("turnscans", id, b)
	}); err != nil {
		t.Fatal(err)
	}
	var key string
	if err := cache.r.QueryRow("SELECT key FROM transcripts").Scan(&key); err != nil {
		t.Fatal(err)
	}
	before, ok, err := cache.Head(key)
	if err != nil || !ok || len(before.Segments) != 1 || len(before.Segments[0].Probe) == 0 {
		t.Fatalf("missing initial file probe: %+v %v", before, err)
	}
	downgradeCache(t, cache)
	cache = reopenCache(t, cache, dbPath)
	checkOrigin := func() {
		t.Helper()
		h, ok, err := cache.Head(key)
		if err != nil || !ok || !h.Reindex || !bytes.Equal(h.Epoch, scan.Epoch) ||
			h.Tailed != before.Tailed || h.Cut != before.Cut || h.Start != before.Start ||
			!reflect.DeepEqual(h.Segments, before.Segments) {
			t.Errorf("missing v16 origin: %+v %v", h, err)
		}
	}
	checkOrigin()
	tailed := data.Len() >= 16<<20
	data.WriteString(`{"role":"agent","id":"more","padding":"` + padding + `"}` + "\n")
	if err := os.WriteFile(path, []byte(data.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if data.Len() < 16<<20 {
		t.Fatal("transcript did not cross the tail threshold")
	}
	if rewrite {
		changed := strings.Replace(data.String(), padding, "y"+padding[1:], 1)
		if err := os.WriteFile(path, []byte(changed), 0600); err != nil {
			t.Fatal(err)
		}
		_, after, _ := run(1)
		if bytes.Equal(after.Epoch, scan.Epoch) {
			t.Fatal("reused epoch despite changed file probe")
		}
		return
	}
	if tailed {
		run(0)
		cache = reopenCache(t, cache, dbPath)
		checkOrigin()
		if m, ok, err := cache.Mark(key, lines); err != nil || !ok || m.Item == 0 {
			t.Fatalf("missing replay marks: %+v %v", m, err)
		}
		if got, err := cache.Usage(key, 0, lines+2); err != nil || len(got) != 0 {
			t.Fatalf("replay already reached the final request: %v %v", got, err)
		}
	}
	check := func(want uint64) {
		t.Helper()
		_, after, usage := run(want)
		if !bytes.Equal(after.Epoch, scan.Epoch) || after.Scanned != want || after.Owner != turn.Id ||
			usage.GetWhy().GetEndpoint() != 1 || usage.Cost != 0 {
			t.Fatalf("lost endpoint ownership on upgrade: %v %v", after, usage)
		}
	}
	check(scan.Scanned + 1)
	cache = reopenCache(t, cache, dbPath)
	data.WriteString(`{"role":"agent","id":"last"}` + "\n")
	if err := os.WriteFile(path, []byte(data.String()), 0600); err != nil {
		t.Fatal(err)
	}
	check(scan.Scanned + 2)
}
