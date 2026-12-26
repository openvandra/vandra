package app

import (
	"bytes"
	"context"
	"math"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	transcriptFromQuery = "transcript.from"
	transcriptBackQuery = "transcript.back"
	// maxFromBytes bounds what a client may ask to be sent at once.
	maxFromBytes = 4 << 20
	// maxFromRead bounds the items read back at once to find the place.
	maxFromRead = 1024
)

// transcriptFrom finds where to follow a transcript from to be sent about
// so many bytes of its latest items, so that a conversation opens with
// what fits a first screen or so rather than a count of items, which can
// be megabytes when tools printed much.
type transcriptFrom struct{ a *App }

func (q transcriptFrom) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	var req apppb.TranscriptFrom
	if proto.Unmarshal(args, &req) != nil {
		return nil, invalid("malformed transcript.from query")
	}
	if !validID(req.GetSession()) || req.GetBytes() == 0 {
		return nil, invalid("transcript.from needs a session and a size")
	}
	return q.a.transcriptPlace(ctx, peer, req.GetSession(), nil, math.MaxUint64, req.GetBytes())
}

// transcriptBack finds, likewise, where to read a transcript back from,
// so that each earlier page is about so many bytes.
type transcriptBack struct{ a *App }

func (q transcriptBack) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	var req apppb.TranscriptBack
	if proto.Unmarshal(args, &req) != nil {
		return nil, invalid("malformed transcript.back query")
	}
	if !validID(req.GetSession()) || req.GetBytes() == 0 || len(req.GetEpoch()) != 16 {
		return nil, invalid("transcript.back needs a session, an epoch and a size")
	}
	return q.a.transcriptPlace(ctx, peer, req.GetSession(), req.GetEpoch(), req.GetBefore(), req.GetBytes())
}

// transcriptPlace answers with the offset of the earliest of session's
// items before end, under epoch if it is set, that keep within size
// bytes, at least the one just before end.
func (a *App) transcriptPlace(ctx context.Context, peer keywire.Peer, session string, epoch []byte, end, size uint64) ([]byte, error) {
	log := transcript(session)
	head, err := a.transcripts.ReadLog(ctx, peer, log, math.MaxUint64, 1, 1)
	if err != nil {
		return nil, err
	}
	if epoch != nil && !bytes.Equal(epoch, head.Epoch[:]) {
		return nil, staleRead()
	}
	read := func(from uint64, limit, maxBytes int) (state.LogPage, error) {
		return a.transcripts.ReadLog(ctx, peer, log, from, limit, maxBytes)
	}
	at, err := placeBack(read, head, min(end, head.Head), int(min(size, maxFromBytes)))
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&apppb.TranscriptPlace{Epoch: head.Epoch[:], Offset: at})
}

// placeBack returns the offset of the earliest of the entries before end
// that keep within budget bytes, at least the one just before end, read
// with read under head's epoch. Each read brings at most what is left of
// the budget, and one entry more: a window of entries that does not fit
// is narrowed towards end until it does.
func placeBack(read func(from uint64, limit, maxBytes int) (state.LogPage, error), head state.LogPage, end uint64, budget int) (uint64, error) {
	at, used, ask := end, 0, uint64(16)
	for at > head.Start && used < budget {
		from := at - min(at-head.Start, ask)
		p, err := read(from, int(at-from), budget-used)
		if err != nil {
			return 0, err
		}
		if p.Epoch != head.Epoch {
			return 0, staleRead()
		}
		if len(p.Entries) == 0 {
			break
		}
		if from+uint64(len(p.Entries)) != at {
			ask = (at - from) / 2
			continue
		}
		for i := len(p.Entries) - 1; i >= 0; i-- {
			if used+len(p.Entries[i]) > budget && at < end {
				return at, nil
			}
			used += len(p.Entries[i])
			at--
		}
		ask = min(ask*2, maxFromRead)
	}
	return at, nil
}
