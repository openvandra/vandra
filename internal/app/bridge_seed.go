package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

// MaxBridgeSeed bounds the record a session's agent's transcript gives an
// engine to start from: its end, from the start of a line.
const MaxBridgeSeed = 16 << 20

// bridgeSeed is session's agent's own record of its conversation: the end
// of its transcript, as the agent wrote it.
func (a *App) bridgeSeed(ctx context.Context, session string) (*apppb.BridgeSeed, error) {
	var r SessionRef
	var agent string
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, session)
		if err != nil {
			return err
		}
		r, agent = ref(s), s.GetAgent()
		return nil
	})
	if err != nil {
		return nil, err
	}
	ag := a.agent(agent)
	if ag == nil {
		return &apppb.BridgeSeed{}, nil
	}
	record, whole, err := transcriptEnd(ag.Transcript(r).Path, MaxBridgeSeed)
	if errors.Is(err, os.ErrNotExist) {
		return &apppb.BridgeSeed{Agent: agent}, nil
	}
	if err != nil {
		return nil, err
	}
	return &apppb.BridgeSeed{Agent: agent, Record: record, Whole: whole}, nil
}

// transcriptEnd reads at most limit bytes from the end of the file at
// path, starting at a line; whole says it is all of it.
func transcriptEnd(path string, limit int64) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	from := max(0, st.Size()-limit)
	b := make([]byte, st.Size()-from)
	if _, err := io.ReadFull(io.NewSectionReader(f, from, int64(len(b))), b); err != nil {
		return nil, false, err
	}
	if from == 0 {
		return b, true, nil
	}
	i := bytes.IndexByte(b, '\n')
	if i < 0 {
		return nil, false, nil
	}
	return b[i+1:], false, nil
}

// sendSeed answers an engine's seed request on ch with seed's record.
func sendSeed(ctx context.Context, ch state.Channel, seed func(context.Context) (*apppb.BridgeSeed, error)) error {
	s := &apppb.BridgeSeed{}
	if seed != nil {
		var err error
		if s, err = seed(ctx); err != nil {
			return err
		}
	}
	b, err := proto.Marshal(s)
	if err != nil {
		return err
	}
	return bridge.WriteChunked(ctx, ch, b)
}
