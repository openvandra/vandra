package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const processListQuery = "process.list"

type processLister struct{ a *App }

// A list reads snapshots. A stop checks the same flags with its transaction's Get.
func (a *App) processWork(get func(string, string) ([]byte, bool, error), id string) (queued, pending bool, err error) {
	b, ok, err := get(queueCollection(id), queueIndex)
	if err != nil {
		return false, false, err
	}
	if ok {
		var q apppb.QueueIndex
		if err := proto.Unmarshal(b, &q); err != nil {
			return false, false, err
		}
		queued = len(q.GetOrder()) > 0 || len(q.GetSteering()) > 0
	}
	_, ids := a.waitingRequests(id)
	for _, rid := range ids {
		b, ok, err := get(requests, rid)
		if err != nil {
			return false, false, err
		}
		if !ok {
			continue
		}
		var r apppb.Request
		if err := proto.Unmarshal(b, &r); err != nil {
			return false, false, err
		}
		if r.GetAnswer() == nil {
			return queued, true, nil
		}
	}
	return queued, false, nil
}

func (l processLister) Query(ctx context.Context, peer keywire.Peer, _ []byte) ([]byte, error) {
	t, ok := tokenFrom(ctx, peer)
	if !ok {
		return nil, forbidden()
	}
	get := func(collection, id string) ([]byte, bool, error) {
		row, ok, err := l.a.srv.Get(ctx, collection, id)
		return row.Data, ok, err
	}
	out := &apppb.ListedProcesses{}
	left := state.DefaultLimits().MaxQueryResult - 16
	var after uint64
	for {
		page, err := l.a.srv.Read(ctx, processesName, after, maxProcessRows, 4<<20)
		if err != nil {
			return nil, err
		}
		for _, row := range page.Rows {
			after = row.Version
			if row.Deleted {
				continue
			}
			b, ok, err := get(sessions, row.ID)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			var s apppb.Session
			if err := proto.Unmarshal(b, &s); err != nil {
				return nil, err
			}
			if !l.a.scopeReaches(t.GetScope(), &s) {
				continue
			}
			queued, pending, err := l.a.processWork(get, row.ID)
			if err != nil {
				return nil, err
			}
			p := &apppb.ListedProcess{
				Id: row.ID, Uri: l.a.sessionURI(row.ID), Title: s.GetTitle(), Agent: s.GetAgent(), State: s.GetState(),
				Queued: proto.Bool(queued), Pending: proto.Bool(pending), Retry: proto.Bool(s.GetRetry() != nil),
				Background: proto.Bool(len(s.GetBackground()) > 0), Subagents: proto.Bool(anyRunning(s.GetSubagents())),
			}
			left -= proto.Size(p) + 4
			if len(out.Processes) == maxProcessRows || left < 0 {
				out.Partial = true
				return proto.Marshal(out)
			}
			out.Processes = append(out.Processes, p)
		}
		if len(page.Rows) == 0 || after >= page.Head {
			return proto.Marshal(out)
		}
	}
}

func mergeProcesses(answers [][]byte, unreachable []string) *apppb.ListedProcesses {
	out := &apppb.ListedProcesses{Unreachable: unreachable}
	left := state.DefaultLimits().MaxQueryResult - 16 - unreachableSize(unreachable)
	for _, b := range answers {
		var l apppb.ListedProcesses
		if proto.Unmarshal(b, &l) != nil {
			out.Partial = true
			continue
		}
		out.Partial = out.Partial || l.GetPartial()
		for _, p := range l.GetProcesses() {
			left -= proto.Size(p) + 4
			if left < 0 {
				out.Partial = true
				return out
			}
			out.Processes = append(out.Processes, p)
		}
	}
	return out
}
