package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"math"
	"strconv"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	readSessionQuery = "session.read"
	defaultReadLimit = 40
	maxReadLimit     = 200
	maxReadBytes     = 64 << 10
)

type sessionReader struct{ a *App }

func staleRead() error {
	return &state.Rejection{Code: "stale", Message: "the session's conversation changed since that cursor; read it again without before"}
}

func (r sessionReader) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	_, token := tokenFrom(ctx, peer)
	var req apppb.ReadSession
	if proto.Unmarshal(args, &req) != nil {
		return nil, invalid("malformed read query")
	}
	if !validID(req.GetId()) {
		return nil, invalid("invalid session id")
	}
	out := &apppb.SessionRead{}
	var failed int64
	// said is what happened in the session since its latest turn.
	var said string
	if err := r.a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, req.GetId())
		if err != nil {
			return err
		}
		out.Session = r.a.sessionParty(s)
		if req.GetBefore() == "" && terminalReadFailure(s) {
			failed = s.Turns
		}
		if req.GetBefore() == "" && s.GetState() == apppb.SessionState_SESSION_STATE_IDLE {
			last, _, err := loadTurn(tx, req.GetId(), turnID(s.GetTurns()))
			if err != nil {
				return err
			}
			said = noteText(last.GetOutcome().GetNote())
		}
		out.WaitingForEarlierWork, err = earlierWorkWait(tx, req.GetId())
		return err
	}); err != nil {
		return nil, err
	}
	log := transcript(req.GetId())
	head, err := r.a.transcripts.readLog(ctx, log, math.MaxUint64, 0, 0)
	if err != nil {
		return nil, err
	}
	before := head.Head
	if c := req.GetBefore(); c != "" {
		epoch, offset, ok := parseReadCursor(c)
		if !ok {
			return nil, invalid("before is not a cursor from read")
		}
		if !bytes.Equal(epoch, head.Epoch[:]) || offset > head.Head {
			return nil, staleRead()
		}
		before = offset
	}
	limit := req.GetLimit()
	if limit == 0 {
		limit = defaultReadLimit
	}
	limit = min(limit, maxReadLimit)
	// A failure before the agent recorded the prompt leaves the previous
	// transcript item looking like the result of this turn. Keep the notice
	// off older pages and never expose the prompt or raw machine error.
	var notice string
	if failed != 0 {
		if err := r.a.srv.Update(ctx, func(tx state.Tx) error {
			notice, err = failureNotice(tx, req.GetId(), failed, head)
			return err
		}); err != nil {
			return nil, err
		}
	}
	var notices []*apppb.ReadTurn
	size := 0
	for _, text := range []string{notice, said} {
		if text != "" {
			notices = append(notices, &apppb.ReadTurn{Role: "notice", Text: text})
			size += len(text)
			limit = max(limit, 1) - 1
		}
	}
	from := max(before-min(before, uint64(limit)), min(head.Start, before))
	if from > 0 {
		out.Before = readCursor(head.Epoch[:], from)
	}
	out.Turns = []*apppb.ReadTurn{}
	var offsets []uint64
	calls := uiCalls{}
	pageStart := from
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
			if token {
				hideLink(&it)
			}
			r.a.priorUICalls(ctx, log, head.Epoch, head.Start, pageStart, calls, &it)
			if turn, ok := calls.render(&it); ok {
				out.Turns = append(out.Turns, turn)
				offsets = append(offsets, from)
				size += len(turn.GetText())
				for len(out.Turns) > 1 && size > maxReadBytes {
					size -= len(out.Turns[0].GetText())
					out.Before = readCursor(head.Epoch[:], offsets[0])
					out.Turns, offsets = out.Turns[1:], offsets[1:]
				}
			}
		}
	}
	out.Turns = append(out.Turns, notices...)
	return proto.Marshal(out)
}

const folderUnavailableNotice = "The latest message did not reach the agent because the session folder was unavailable."

func terminalReadFailure(s *apppb.Session) bool {
	return s.GetState() == apppb.SessionState_SESSION_STATE_IDLE && s.GetRetry() == nil && s.GetElsewhere() == nil &&
		s.GetLastTurn().GetStatus() == apppb.TurnStatus_TURN_STATUS_FAILED
}

// Recheck the session and its queue together after opening the log.
func failureNotice(tx state.Tx, id string, failed int64, head state.LogPage) (string, error) {
	s, err := loadSession(tx, id)
	if err != nil || s.Turns != failed || !terminalReadFailure(s) {
		return "", err
	}
	t, _, err := loadTurn(tx, id, turnID(failed))
	if err != nil {
		return "", err
	}
	if !t.GetUnrecorded() || t.GetCompaction() || t.GetRewound() || t.End == nil ||
		t.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED || t.Start != t.GetEnd() {
		return "", nil
	}
	// A due retry moves from Session.Retry to the queue if no slot is free.
	q, err := loadQueue(tx, id)
	if err != nil {
		return "", err
	}
	for _, key := range q.index.Order {
		m, err := q.entry(key)
		if err != nil || m.GetRetry() != 0 || m.GetLimit() {
			return "", err
		}
	}
	anchor := t
	if len(t.Epoch) == 0 {
		// A cold failStarting has no position. External turns do not
		// advance s.Turns, so check the preceding recorded end instead.
		if t.StartedMs != 0 || t.Start != 0 {
			return "", nil
		}
		anchor = nil
		if failed > 1 {
			anchor, _, err = loadTurn(tx, id, turnID(failed-1))
			if err != nil {
				return "", err
			}
		}
		if anchor == nil || anchor.Rewound || anchor.End == nil || len(anchor.Epoch) == 0 {
			return "This Node's last dispatch failed. Its order relative to the transcript is unknown.", nil
		}
	}
	if anchor.GetEnd() != head.Head || !bytes.Equal(anchor.Epoch, head.Epoch[:]) {
		return "", nil
	}
	if t.GetOutcome().GetCode() == "folder_unavailable" {
		return folderUnavailableNotice, nil
	}
	return "The latest turn failed without recording a message in the transcript.", nil
}

// readCursor is where a read left off: the transcript's epoch, then the
// offset of the earliest item read.
func readCursor(epoch []byte, offset uint64) string {
	return base64.RawURLEncoding.EncodeToString(epoch) + "." + strconv.FormatUint(offset, 10)
}

func parseReadCursor(c string) ([]byte, uint64, bool) {
	e, o, ok := strings.Cut(c, ".")
	epoch, err := base64.RawURLEncoding.DecodeString(e)
	offset, perr := strconv.ParseUint(o, 10, 64)
	if !ok || err != nil || len(epoch) == 0 || len(epoch) > 32 || perr != nil || strconv.FormatUint(offset, 10) != o {
		return nil, 0, false
	}
	return epoch, offset, true
}
