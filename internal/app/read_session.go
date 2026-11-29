package app

import (
	"bytes"
	"context"
	"math"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	readSessionQuery = "sessions.read"
	defaultReadLimit = 40
	maxReadLimit     = 200
	maxReadBytes     = 64 << 10
)

type sessionReader struct{ a *App }

func staleRead() error {
	return &state.Rejection{Code: "stale", Message: "the session's conversation changed since that cursor; read it again without before"}
}

func (r sessionReader) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var req apppb.ReadSession
	if proto.Unmarshal(args, &req) != nil {
		return nil, invalid("malformed read query")
	}
	if !validID(req.GetId()) {
		return nil, invalid("invalid session id")
	}
	out := &apppb.SessionRead{}
	if err := r.a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		out.Session, err = r.a.party(tx, req.GetId())
		return err
	}); err != nil {
		return nil, err
	}
	log := transcript(req.GetId())
	head, err := r.a.transcripts.readLog(ctx, log, math.MaxUint64, 0, 0)
	if err != nil {
		return nil, err
	}
	before := req.GetBefore()
	if len(req.GetEpoch()) == 0 {
		before = head.Head
	} else if !bytes.Equal(req.GetEpoch(), head.Epoch[:]) || before > head.Head {
		return nil, staleRead()
	}
	limit := req.GetLimit()
	if limit == 0 {
		limit = defaultReadLimit
	}
	limit = min(limit, maxReadLimit)
	from := max(before-min(before, uint64(limit)), min(head.Start, before))
	out.Start, out.Epoch = from, head.Epoch[:]
	out.Turns = []*apppb.ReadTurn{}
	var offsets []uint64
	size := 0
	for from < before {
		page, err := r.a.transcripts.readLog(ctx, log, from, int(before-from), 256<<10)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(page.Epoch[:], head.Epoch[:]) || before > page.Head || len(page.Entries) == 0 {
			return nil, staleRead()
		}
		for _, b := range page.Entries[:min(len(page.Entries), int(before-from))] {
			var it apppb.Item
			if err := proto.Unmarshal(b, &it); err != nil {
				return nil, err
			}
			from++
			if turn, ok := readTurn(&it); ok {
				out.Turns = append(out.Turns, turn)
				offsets = append(offsets, from)
				size += len(turn.GetText())
				for len(out.Turns) > 1 && size > maxReadBytes {
					size -= len(out.Turns[0].GetText())
					out.Start = offsets[0]
					out.Turns, offsets = out.Turns[1:], offsets[1:]
				}
			}
		}
	}
	return proto.Marshal(out)
}
