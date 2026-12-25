package fakeagent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestCompactStreamsSummaryThenAppendsIt(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	out := &binder{liveFunc: func(app.Live) error { return nil }}
	if err := a.Turn(context.Background(), session, app.Prompt{Text: "hello"}, out); err != nil {
		t.Fatal(err)
	}
	var partials, ids []string
	out.liveFunc = func(l app.Live) error {
		partials = append(partials, l.Item.GetCompaction().GetSummary())
		ids = append(ids, l.Item.GetId())
		return nil
	}
	if err := a.Compact(context.Background(), app.SessionRef{ID: session.ID, Native: session.ID}, out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(partials, "|"); got != "Summary|Summary of|Summary of the|Summary of the conversation|Summary of the conversation so|Summary of the conversation so far" {
		t.Fatalf("partials %q", got)
	}
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("summary ids %q", ids)
		}
	}
	if got := strings.Join(transcript(t, a), "|"); got != "user:hello|agent:You said: hello|compaction:Summary of the conversation so far" {
		t.Fatalf("transcript %q", got)
	}
	if len(out.bound) != 1 {
		t.Fatalf("rebound native session: %q", out.bound)
	}
}

func TestCompactForkCopiesAndBinds(t *testing.T) {
	a := Agent{Dir: t.TempDir()}
	out := &binder{liveFunc: func(app.Live) error { return nil }}
	if err := a.Turn(context.Background(), session, app.Prompt{Text: "original"}, out); err != nil {
		t.Fatal(err)
	}
	fork := app.SessionRef{ID: "copy", ForkFrom: session.ID}
	if err := a.Compact(context.Background(), fork, out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(out.bound, ","); got != "s,copy" {
		t.Fatalf("bound %q", got)
	}
	if got := strings.Join(transcriptOf(t, a, fork), "|"); got != "user:original|agent:You said: original|compaction:Summary of the conversation so far" {
		t.Fatalf("fork %q", got)
	}
	if got := strings.Join(transcript(t, a), "|"); got != "user:original|agent:You said: original" {
		t.Fatalf("original %q", got)
	}
}

func TestCancelledCompactionIsWrittenAsInterrupted(t *testing.T) {
	for _, before := range []bool{false, true} {
		t.Run(map[bool]string{false: "during", true: "before"}[before], func(t *testing.T) {
			a := Agent{Dir: t.TempDir()}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if before {
				cancel()
				a.Delay = time.Hour
			}
			err := a.Compact(ctx, session, liveFunc(func(app.Live) error {
				cancel()
				return nil
			}))
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("error %v", err)
			}
			if got := strings.Join(transcript(t, a), "|"); got != "interruption" {
				t.Fatalf("transcript %q", got)
			}
		})
	}
}

func TestNodePublishesCompactionCapability(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	store, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		t.Fatal(err)
	}
	agent := Agent{Dir: t.TempDir()}
	a := app.New(
		app.Offered{ID: "fake", Agent: agent},
		app.Offered{ID: "plain", Agent: struct{ app.Agent }{agent}},
	)
	srv, err := state.Open(ctx, state.Options{Store: store, Collections: a.Collections(), Feeds: a.Feeds(), Limits: app.Limits()})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(srv); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("Node stopped with %v", err)
		}
	}()
	for {
		page, err := srv.Read(ctx, "agents", 0, 10, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Rows) == 2 {
			for _, row := range page.Rows {
				offered := &apppb.Agent{}
				if err := proto.Unmarshal(row.Data, offered); err != nil {
					t.Fatal(err)
				}
				if offered.GetCompact() != (offered.GetId() == "fake") {
					t.Fatalf("offered agent %v", offered)
				}
			}
			return
		}
		if ctx.Err() != nil {
			t.Fatal("agents never published")
		}
		time.Sleep(time.Millisecond)
	}
}
