package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/groupnet"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// maxConsensusArgs is a batch of messages with its framing.
	maxConsensusArgs = groupnet.MaxBatch + 16<<10
	// maxGroupSnapshot bounds a snapshot blob fetched from another Node: the
	// document and the op ledger at their bounds, encoded.
	maxGroupSnapshot = 16 << 20
	// deliverWait and fetchWait bound sending a batch and fetching a
	// snapshot.
	deliverWait = 10 * time.Second
	fetchWait   = 2 * time.Minute
)

var errNoConsensusNode = errors.New("app: no single Node of the Network has that consensus id")

// groupTransport carries the group's messages to other Nodes of the
// Network over keywire.
type groupTransport struct {
	a *App
	s *groupnet.Sender
}

func (t groupTransport) Send(to uint64, msg []byte) {
	if err := t.s.Send(to, msg); err != nil {
		slog.Warn("consensus message rejected", "bytes", len(msg), "limit", groupnet.MaxMessage, "err", err)
	}
}

func (t groupTransport) Fetch(ctx context.Context, from uint64, d [32]byte) ([]byte, error) {
	node, ok := t.a.consensusNode(from)
	if !ok {
		return nil, errNoConsensusNode
	}
	ctx, cancel := context.WithTimeout(ctx, fetchWait)
	defer cancel()
	cl, err := t.a.Nodes.Client(ctx, node)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if _, err := cl.ReadBlob(ctx, consensusBlobs+hex.EncodeToString(d[:]), &buf, state.BlobRead{MaxSize: maxGroupSnapshot}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// deliverConsensus sends a batch to the Node whose consensus id is to.
func (a *App) deliverConsensus(ctx context.Context, to uint64, batch [][]byte) error {
	if !groupnet.Check(batch) {
		return errors.New("app: invalid or oversized consensus batch")
	}
	node, ok := a.consensusNode(to)
	if !ok {
		return errNoConsensusNode
	}
	ctx, cancel := context.WithTimeout(ctx, deliverWait)
	defer cancel()
	cl, err := a.Nodes.Client(ctx, node)
	if err != nil {
		return err
	}
	_, err = cl.Query(ctx, consensusRecvQuery, mustMarshal(&apppb.ConsensusMessages{Messages: batch}))
	return err
}

// consensusReceiver takes batches from the Network's other Nodes; the
// group drops what a Node that is not a member sends it.
type consensusReceiver struct{ a *App }

func (r consensusReceiver) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	g := r.a.group.node.Load()
	if g == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node runs no consensus group"}
	}
	if !r.a.networkNode(peer) {
		return nil, forbidden()
	}
	from := consensusID(peer.Node)
	if n, ok := r.a.consensusNode(from); !ok || n != peer.Node {
		return nil, forbidden()
	}
	m := &apppb.ConsensusMessages{}
	if proto.Unmarshal(args, m) != nil {
		return nil, invalid("malformed batch")
	}
	if !groupnet.Check(m.GetMessages()) {
		return nil, invalid("invalid or oversized consensus batch")
	}
	for _, b := range m.GetMessages() {
		g.Recv(from, b)
	}
	return nil, nil
}

// consensusSnapshots serves this Node's snapshots by digest.
type consensusSnapshots struct{ a *App }

func (s consensusSnapshots) ReadBlob(_ context.Context, peer keywire.Peer, name string, _ []byte) ([]byte, bool, error) {
	g := s.a.group.node.Load()
	d, err := hex.DecodeString(strings.TrimPrefix(name, consensusBlobs))
	if g == nil || err != nil || len(d) != 32 {
		return nil, false, nil
	}
	from := consensusID(peer.Node)
	if n, ok := s.a.consensusNode(from); !ok || n != peer.Node || !s.a.networkNode(peer) {
		return nil, false, nil
	}
	b, ok := g.ServeSnapshot(from, [32]byte(d))
	return b, ok, nil
}

// groupStore keeps the registrar's state machine in the Node's store.
type groupStore struct{ a *App }

func (s groupStore) Update(ctx context.Context, fn func(registrar.Tx) error) error {
	return s.a.update(ctx, func(tx state.Tx) error { return fn(tx) })
}

func (s groupStore) Load(ctx context.Context) (map[string][]byte, error) {
	rows := map[string][]byte{}
	var after uint64
	for {
		page, err := s.a.srv.Read(ctx, registrar.Collection, after, sessionPage, 4<<20)
		if err != nil {
			return nil, err
		}
		for _, r := range page.Rows {
			after = r.Version
			if r.Deleted {
				delete(rows, r.ID)
			} else {
				rows[r.ID] = r.Data
			}
		}
		if len(page.Rows) == 0 || after >= page.Head {
			return rows, nil
		}
	}
}
