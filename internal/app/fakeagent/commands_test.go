package fakeagent

import (
	"context"
	"errors"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type commandOutput struct {
	liveFunc
	list []*apppb.Command
	err  error
}

func (o *commandOutput) Commands(list []*apppb.Command) error {
	o.list = list
	return o.err
}

func TestCommandsAreOfferedAndReportedDuringTurns(t *testing.T) {
	var commanded app.Commanded = Agent{Dir: t.TempDir()}
	list, err := commanded.Commands(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := &apppb.SessionCommands{Commands: []*apppb.Command{
		{Name: "tidy", Description: "Tidy the rows", ArgumentHint: "<row>"},
		{Name: "count", Description: "Count the trees"},
	}}
	if !proto.Equal(&apppb.SessionCommands{Commands: list}, want) {
		t.Fatalf("offered commands %v, want %v", list, want)
	}
	want.Commands = append(want.Commands, &apppb.Command{Name: "harvest", Description: "Harvest what is ripe"})
	a := Agent{Dir: t.TempDir()}
	for range 2 {
		out := &commandOutput{liveFunc: func(app.Live) error { return nil }}
		if err := a.Turn(context.Background(), session, app.Prompt{Text: "hello"}, out); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(&apppb.SessionCommands{Commands: out.list}, want) {
			t.Fatalf("session commands %v, want %v", out.list, want)
		}
	}
}

func TestTurnReturnsCommandReportErrors(t *testing.T) {
	failure := errors.New("report failed")
	out := &commandOutput{err: failure}
	err := (Agent{Dir: t.TempDir()}).Turn(context.Background(), session, app.Prompt{Text: "hello"}, out)
	if !errors.Is(err, failure) {
		t.Fatalf("turn error %v, want %v", err, failure)
	}
}
