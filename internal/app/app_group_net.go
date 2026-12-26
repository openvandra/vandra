package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	consgroup "github.com/openvandra/vandra/internal/app/internal/group"
	"github.com/openvandra/vandra/internal/app/internal/groupnet"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"github.com/openvandra/vandra/internal/apppb"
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

func (r consensusReceiver) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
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
	if len(m.Messages) == 1 && len(m.Messages[0]) > 0 && m.Messages[0][0] == recoveryQuery {
		return g.RecoveryQuery(ctx, from, m.Messages[0][1:])
	}
	for _, b := range m.GetMessages() {
		g.Recv(from, b)
	}
	return nil, nil
}

const recoveryQuery byte = 0xf0

func (t groupTransport) exchange(ctx context.Context, id uint64, b []byte) ([]byte, error) {
	node, ok := t.a.consensusNode(id)
	if !ok {
		return nil, errNoConsensusNode
	}
	client, err := t.a.Nodes.Client(ctx, node)
	if err != nil {
		return nil, unreachable(err)
	}
	batch := [][]byte{append([]byte{recoveryQuery}, b...)}
	if !groupnet.Check(batch) {
		return nil, registrar.ErrFull
	}
	answer, err := client.Query(ctx, consensusRecvQuery, mustMarshal(&apppb.ConsensusMessages{Messages: batch}))
	return answer, unreachable(err)
}

// declines are the keywire errors that say somebody declined or that the
// Node speaks another version. A failed dial wraps the last one it met.
var declines = []error{keywire.ErrBusy, keywire.ErrRefused, keywire.ErrNotAdmitted, keywire.ErrConflictedNode, keywire.ErrIncompatibleVersion}

// unreachable marks err for the group when no path reached the Node.
func unreachable(err error) error {
	if !errors.Is(err, keywire.ErrUnreachable) || slices.ContainsFunc(declines, func(e error) bool { return errors.Is(err, e) }) {
		return err
	}
	return fmt.Errorf("%w: %w", consgroup.ErrUnreachable, err)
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
	return s.load(ctx, registrar.Collection)
}

func (s groupStore) load(ctx context.Context, collection string) (map[string][]byte, error) {
	rows := map[string][]byte{}
	total := 0
	var after uint64
	for {
		page, err := s.a.srv.Read(ctx, collection, after, sessionPage, 4<<20)
		if err != nil {
			return nil, err
		}
		for _, r := range page.Rows {
			total += len(r.Data) + len(r.ID)
			if total > 32<<20 || len(rows) >= 32768 {
				return nil, registrar.ErrFull
			}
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
