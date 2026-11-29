package app

import (
	"context"
	"errors"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type commandReport struct {
	list []*apppb.Command
	done chan error
}

type reportingGate struct {
	*gate
	reports chan commandReport
}

func (g reportingGate) Turn(ctx context.Context, _ SessionRef, p Prompt, out Output) error {
	g.started <- p.Text
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case r := <-g.reports:
			r.done <- out.Commands(r.list)
		}
	}
}

func TestSessionCommandsReplaceReportsAndSkipUnchanged(t *testing.T) {
	reports := make(chan commandReport)
	f := newFixtureWith(t, func(g *gate) Agent { return reportingGate{gate: g, reports: reports} })
	create(f)
	if len(f.rows(commands)) != 0 {
		t.Fatal("session has commands before its agent reported them")
	}
	f.must("session.send", send("one"))
	f.started("one")
	report := func(list []*apppb.Command) {
		t.Helper()
		r := commandReport{list: list, done: make(chan error, 1)}
		select {
		case reports <- r:
		case <-f.ctx.Done():
			t.Fatal("agent did not take command report")
		}
		select {
		case err := <-r.done:
			if err != nil {
				t.Fatal(err)
			}
		case <-f.ctx.Done():
			t.Fatal("command report did not finish")
		}
	}
	stored := func() *apppb.SessionCommands {
		t.Helper()
		b, ok := f.rows(commands)[sid]
		if !ok {
			t.Fatal("no session commands entry")
		}
		list := &apppb.SessionCommands{}
		if err := proto.Unmarshal(b, list); err != nil {
			t.Fatal(err)
		}
		return list
	}
	unchanged := func(list []*apppb.Command) {
		t.Helper()
		page, err := f.srv.Read(f.ctx, commands, 0, 1000, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		report(list)
		changes, err := f.srv.Read(f.ctx, commands, page.Head, 1000, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if len(changes.Rows) != 0 {
			t.Fatalf("unchanged report wrote %v", changes.Rows)
		}
	}

	report(commandList())
	checkCommandList(t, stored().GetCommands())
	unchanged(commandList())
	unchanged(stored().GetCommands())
	want := &apppb.SessionCommands{Commands: []*apppb.Command{{Name: "count", Description: "Count the trees"}}}
	report(want.GetCommands())
	if got := stored(); !proto.Equal(got, want) {
		t.Fatalf("replacement %v, want %v", got, want)
	}
	report([]*apppb.Command{{Name: "/invalid"}})
	if got := stored(); len(got.GetCommands()) != 0 {
		t.Fatalf("empty override %v", got)
	}
	unchanged(nil)
	unchanged([]*apppb.Command{})
}

func TestSessionCommandsStoreAnInitialEmptyReport(t *testing.T) {
	f := newFixture(t)
	create(f)
	o := &output{a: f.app, id: sid, t: &turn{ctx: f.ctx}}
	if err := o.Commands([]*apppb.Command{{Name: "/invalid"}}); err != nil {
		t.Fatal(err)
	}
	b, ok := f.rows(commands)[sid]
	if !ok {
		t.Fatal("empty report did not create a session override")
	}
	got := &apppb.SessionCommands{}
	if err := proto.Unmarshal(b, got); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(got, &apppb.SessionCommands{}) {
		t.Fatalf("empty override %v", got)
	}
}

func TestSessionCommandsDoNotWriteAfterCancellation(t *testing.T) {
	f := newFixture(t)
	create(f)
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	o := &output{a: f.app, id: sid, t: &turn{ctx: ctx}}
	if err := o.Commands([]*apppb.Command{{Name: "tidy"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("command report error %v, want cancellation", err)
	}
	if len(f.rows(commands)) != 0 {
		t.Fatal("cancelled report stored commands")
	}
}
