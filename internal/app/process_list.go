package app

import (
	"context"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const processListQuery = "process.list"

type processLister struct{ a *App }

// processWork reads the flags again in the stop transaction. A listing
// may already be stale when the caller asks to stop the process.
func (a *App) processWork(tx state.Tx, id string) (queued, pending bool, err error) {
	q, err := loadQueue(tx, id)
	if err != nil {
		return false, false, err
	}
	queued = len(q.index.GetOrder()) > 0 || len(q.index.GetSteering()) > 0
	_, ids := a.waitingRequests(id)
	for _, rid := range ids {
		r, ok, err := loadRequest(tx, rid)
		if err != nil {
			return false, false, err
		}
		if ok && r.GetAnswer() == nil {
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
	out := &apppb.ListedProcesses{}
	var after uint64
	for {
		page, err := l.a.srv.Read(ctx, processesName, after, maxProcessRows, 4<<20)
		if err != nil {
			return nil, err
		}
		err = l.a.srv.Update(ctx, func(tx state.Tx) error {
			for _, row := range page.Rows {
				after = row.Version
				if row.Deleted {
					continue
				}
				s, err := loadSession(tx, row.ID)
				if isNotFound(err) {
					continue
				}
				if err != nil {
					return err
				}
				if !l.a.scopeReaches(t.GetScope(), s) {
					continue
				}
				queued, pending, err := l.a.processWork(tx, row.ID)
				if err != nil {
					return err
				}
				out.Processes = append(out.Processes, &apppb.ListedProcess{
					Id: row.ID, Uri: l.a.sessionURI(row.ID), Title: s.GetTitle(), Agent: s.GetAgent(), State: s.GetState(),
					Queued: proto.Bool(queued), Pending: proto.Bool(pending),
				})
				if len(out.Processes) == maxProcessRows {
					out.Partial = after < page.Head
					break
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(page.Rows) == 0 || after >= page.Head || out.Partial {
			break
		}
	}
	return proto.Marshal(out)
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
