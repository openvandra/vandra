package app

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/synctest"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type undeclaredWindows struct{ windowAgent }

func (undeclaredWindows) Declares(c reflect.Type) bool {
	return c != reflect.TypeFor[ContextWindowResolver]()
}

func TestUndeclaredWindowsLeaveTheListedUsageAlone(t *testing.T) {
	a := New(Offered{ID: "old", Name: "Old", Agent: undeclaredWindows{}})
	srv := openState(a, memStore())
	err := srv.Update(t.Context(), func(tx state.Tx) error {
		for _, id := range []string{"reported", "estimated"} {
			s := &apppb.Session{Id: id, Native: id, Agent: "old"}
			if err := tx.Put(sessions, id, mustMarshal(s)); err != nil {
				return err
			}
			u := &apppb.SessionUsage{Context: 500, Window: 2000, EstimatedWindow: id == "estimated"}
			if err := tx.Put(usage, pastID(s.Agent, id), mustMarshal(u)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got := listSessions(t, a, 0).GetSessions()
	if len(got) != 2 || got[0].GetContextTokens() != 500 || got[0].ContextWindow != nil || got[0].ContextPercent != nil || got[1].GetContextPercent() != 25 {
		t.Fatalf("sessions: %v", got)
	}
}

type windowReply struct {
	windows []int64
	err     error
	late    bool
}

func (r windowReply) ContextWindows(ctx context.Context, _ []*apppb.PluginContextWindow) ([]int64, error) {
	if r.late {
		<-ctx.Done()
	}
	return r.windows, r.err
}

func TestWindowBatchKeepsMeasurementsWhenThePluginCannotResolve(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply windowReply
	}{
		{"late", windowReply{windows: []int64{100, 100}, late: true}},
		{"error", windowReply{windows: []int64{100, 100}, err: errors.New("unavailable")}},
		{"short", windowReply{windows: []int64{100}}},
		{"long", windowReply{windows: []int64{100, 100, 100}}},
		{"invalid", windowReply{windows: []int64{-1, maxExitWindow + 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				measured := &apppb.ListedSession{ContextTokens: proto.Int64(500)}
				setWindow(measured, 2000)
				unknown := &apppb.ListedSession{ContextTokens: proto.Int64(500)}
				b := windowBatch{agent: tc.reply}
				b.add(measured, nil)
				b.add(unknown, nil)
				// No provider in the batch, so listing needs no state server.
				if err := b.resolve(t.Context(), &App{}); err != nil {
					t.Fatal(err)
				}
				if measured.GetContextWindow() != 2000 || measured.GetContextPercent() != 25 || unknown.ContextWindow != nil || unknown.ContextPercent != nil {
					t.Fatalf("sessions: %v", b.sessions)
				}
			})
		})
	}
}
