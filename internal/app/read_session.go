package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"math"
	"strconv"
	"strings"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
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
	var failed *apppb.Turn
	if err := r.a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, req.GetId())
		if err != nil {
			return err
		}
		out.Session = r.a.sessionParty(s)
		if req.GetBefore() == "" && terminalReadFailure(s) {
			failed, _, err = loadTurn(tx, s.Id, turnID(s.Turns))
			if err != nil {
				return err
			}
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
	if r.failedAtHead(ctx, req.GetId(), failed, head) {
		notice = "The latest turn failed without recording a message in the transcript."
		if failed.GetOutcome().GetCode() == "folder_unavailable" {
			notice = "The latest message did not reach the agent because the session folder was unavailable."
		}
		limit--
	}
	from := max(before-min(before, uint64(limit)), min(head.Start, before))
	if from > 0 {
		out.Before = readCursor(head.Epoch[:], from)
	}
	out.Turns = []*apppb.ReadTurn{}
	var offsets []uint64
	size := len(notice)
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
			if turn, ok := readTurn(&it); ok {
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
	if notice != "" {
		out.Turns = append(out.Turns, &apppb.ReadTurn{Role: "notice", Text: notice})
	}
	return proto.Marshal(out)
}

func terminalReadFailure(s *apppb.Session) bool {
	return s.GetState() == apppb.SessionState_SESSION_STATE_IDLE && s.GetRetry() == nil &&
		s.GetLastTurn().GetStatus() == apppb.TurnStatus_TURN_STATUS_FAILED
}

func (r sessionReader) failedAtHead(ctx context.Context, id string, t *apppb.Turn, head state.LogPage) bool {
	if !t.GetUnrecorded() || t.GetCompaction() || t.GetRewound() || t.End == nil ||
		t.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED || t.Start != t.GetEnd() {
		return false
	}
	if len(t.Epoch) != 0 {
		return t.Start == head.Head && bytes.Equal(t.Epoch, head.Epoch[:])
	}
	// failStarting has no position before the transcript is indexed.
	// Recheck ownership and the latest turn after opening the log.
	if t.StartedMs != 0 || t.Start != 0 {
		return false
	}
	s, ok := r.a.storedSession(ctx, id)
	return ok && s.GetElsewhere() == nil && terminalReadFailure(s) && turnID(s.Turns) == t.Id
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
