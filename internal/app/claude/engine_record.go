package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
)

// A conversation goes on in the Claude Code session that answered it:
// resumed, Claude Code sends the model what it sent before, which the
// model reads from its cache. A request carries its conversation, but not
// what the engine's Claude Code adds to it where it starts, nor in a form
// Claude Code takes as its own history: only its own record does. The
// caller keeps it: after each answer the run gives it what Claude Code
// added to the record, and a run that is to go on from it, its own having
// ended (to make room, or as this process did, or on another machine),
// gets it back, and takes it only as validRecord says Claude Code writes
// one. Here it is kept only while its run lives.

// recordWait bounds waiting, once Claude Code has closed a turn, for it
// to have written the answer to its record; recordPoll is how often it is
// looked at meanwhile.
const (
	recordWait = 2 * time.Second
	recordPoll = 10 * time.Millisecond
)

// recordKeep bounds giving the caller what was added to the record, a
// run's next answer waiting on it: as long as the longest record takes
// over a slow link.
const recordKeep = 5 * time.Minute

// engineState is what a record kept with the caller says of the
// conversation it holds, as the run was after it: the settings it was
// started with, and what it was given and said.
type engineState struct {
	Settings string           `json:"settings"`
	Conv     bridgeconv.State `json:"conv"`
}

// recalled is a record given back that a run goes on from.
type recalled struct {
	session string
	conv    bridgeconv.Conversation
	in      bridgeconv.Input
	data    []byte
}

// recall finds, among the records the caller keeps, the one turn goes on
// from, started as settings say, and reads it whole; free says a session
// is answering in no run, after ending one between answers that holds it.
func recall(ctx context.Context, records bridge.RecordStore, settings string, turn *apppb.BridgeTurn, free func(string) bool) (recalled, bool) {
	heads, err := records.Recall(ctx, &apppb.BridgeRecall{})
	if err != nil {
		return recalled{}, false
	}
	for i, h := range heads.GetRecords() {
		var st engineState
		if i == bridge.MaxRecordHeads || json.Unmarshal(h.GetState(), &st) != nil || st.Settings != settings ||
			len(st.Conv.Pending) != 0 || !isUUID(h.GetSession()) || h.GetSize() <= 0 || h.GetSize() > bridge.MaxRecord {
			continue
		}
		conv := bridgeconv.Restore(st.Conv)
		in, ok := conv.Follows(turn)
		if !ok || !free(h.GetSession()) {
			continue
		}
		data, ok := fetch(ctx, records, h)
		if !ok {
			return recalled{}, false
		}
		return recalled{session: h.GetSession(), conv: conv, in: in, data: data}, true
	}
	return recalled{}, false
}

// fetch reads head's record, piece by piece.
func fetch(ctx context.Context, records bridge.RecordStore, head *apppb.BridgeRecord) ([]byte, bool) {
	data := make([]byte, 0, head.GetSize())
	for n := 0; int64(len(data)) < head.GetSize() && n < bridge.MaxRecordPieces; n++ {
		got, err := records.Recall(ctx, &apppb.BridgeRecall{Session: head.GetSession(), Piece: int32(n)})
		if err != nil || len(got.GetRecords()) != 1 {
			return nil, false
		}
		p := got.GetRecords()[0]
		if p.GetOffset() != int64(len(data)) || len(p.GetData()) == 0 || int64(len(data)+len(p.GetData())) > head.GetSize() {
			return nil, false
		}
		data = append(data, p.GetData()...)
	}
	return data, int64(len(data)) == head.GetSize()
}

// workForms are the names session's working folder has on any machine,
// and here, for a record to name.
func workForms(here, session string) []string {
	return []string{here, "/tmp/vandra-engine/" + session, "/private/tmp/vandra-engine/" + session, `C:\ProgramData\Vandra\engine\` + session}
}

// keep has the caller keep what the run's Claude Code added to its record
// since it last did, once it has written the answer just given: whole
// lines, in pieces, the last saying what conversation the record now
// holds. What is not kept now is given with the next answer.
func (r *run) keep(ctx context.Context) {
	if r.records == nil || r.unkept {
		return
	}
	path := filepath.Join(r.dir, r.claude+".jsonl")
	var data []byte
	for wait := time.Now().Add(recordWait); ; {
		data = readFrom(path, r.sent)
		if r.wrote(data) {
			break
		}
		if time.Now().After(wait) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(recordPoll):
		}
	}
	state, _ := json.Marshal(engineState{Settings: r.settings, Conv: r.conv.State()})
	if len(state) > bridge.MaxRecordState || r.sent+int64(len(data)) > bridge.MaxRecord {
		// Too long to keep: the conversation starts anew in its next run.
		r.unkept = true
		return
	}
	for len(data) > 0 {
		n := min(len(data), bridge.MaxRecordPiece)
		rec := &apppb.BridgeRecord{Session: r.claude, Offset: r.sent, Data: data[:n]}
		if n == len(data) {
			rec.Size, rec.State = r.sent+int64(n), state
		}
		if err := r.records.Keep(ctx, rec); err != nil {
			slog.Warn("bridge record not kept", "agent", "claude", "error", err)
			return
		}
		r.sent, data = r.sent+int64(n), data[n:]
	}
}

// readFrom is the whole lines of the file at path from offset on.
func readFrom(path string, offset int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(io.NewSectionReader(f, offset, bridge.MaxRecord+1), bridge.MaxRecord+1))
	if err != nil {
		return nil
	}
	return b[:bytes.LastIndexByte(b, '\n')+1]
}

// wrote tells whether data holds the last block of the model's last
// message, as Claude Code writes each block of a message on a line of its
// own once the message is done.
func (r *run) wrote(data []byte) bool {
	if r.said == "" {
		return false
	}
	id := []byte(`"` + r.said + `"`)
	for line := range bytes.Lines(data) {
		if !bytes.Contains(line, id) {
			continue
		}
		var entry struct {
			Type    string `json:"type"`
			Block   *int   `json:"apiBlockIndex"`
			Message struct {
				ID string `json:"id"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &entry) == nil && entry.Type == "assistant" && entry.Message.ID == r.said &&
			(entry.Block == nil || *entry.Block >= r.lastBlock) {
			return true
		}
	}
	return false
}
