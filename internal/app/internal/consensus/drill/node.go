package drill

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/consensus/raft"
)

// Net is what a Node reaches its peers through: consensus messages,
// kernel calls (gossip, blobs, recovery queries) and a clock that keeps
// counting while a machine sleeps.
type Net interface {
	Send(from, to uint64, msg []byte)
	Reachable(from uint64) []*Node
	Now() time.Duration
}

// Kernel periods, in plugin ticks of 200 ms.
const (
	gossipEvery = 5  // 1 s
	stampEvery  = 50 // 10 s
	maxStampAge = time.Hour
	keptHashes  = 64
	hashEvery   = 8 // state hashes are compared at every 8th index
	maxPending  = 1024
	maxReads    = 1024
	waitFor     = 30 * time.Second
)

// ErrExpired answers a write or read whose outcome did not arrive in
// time: its proposal may have been lost with a leader. A write may be
// retried under the same op.
var ErrExpired = errors.New("drill: no answer in time; retry under the same op")

// ErrDropped answers a read the Node dropped when it changed epoch.
var ErrDropped = errors.New("drill: read dropped by a change of configuration")

// Node is one member's kernel: it owns the document, its own restriction
// store and the recovery ledger, and drives its consensus plugin.
type Node struct {
	ID   uint64
	net  Net
	disk *raft.Disk
	cons consensus.Plugin

	// Persisted, as if on disk.
	doc       *Doc
	store     map[string]Restriction
	recovered map[string]Recovery
	blobs     map[[32]byte][]byte
	blobOrder [][32]byte

	// SnapEvery is how many applied entries trigger a kernel snapshot.
	SnapEvery uint64
	lastSnap  uint64
	snapConf  string

	// Volatile: lost on restart.
	ticks     int
	status    consensus.Status
	readyTerm uint64
	pending   map[string]*Pending
	reads     map[string]*Read
	stamp     *Stamp
	round     *round
	hashes    map[uint64][32]byte
	Diverged  bool
	Discarded []string
	readSeq   int
	installs  int
}

// Pending is a write waiting for its entry to be applied.
type Pending struct {
	Op     string
	Done   bool
	Result Result
	// Err is set, with Done, when the outcome is unknown.
	Err      error
	digest   string
	deadline time.Duration
}

// NewNode returns a Node that has not joined a group.
func NewNode(id uint64, net Net) *Node {
	n := &Node{
		ID:        id,
		net:       net,
		disk:      raft.NewDisk(),
		store:     map[string]Restriction{},
		recovered: map[string]Recovery{},
		blobs:     map[[32]byte][]byte{},
		SnapEvery: 10000,
	}
	n.volatile()
	return n
}

// volatile drops what a restart loses; reads and writes in flight are
// answered, not left hanging.
func (n *Node) volatile() {
	for _, r := range n.reads {
		r.Done, r.Err = true, ErrDropped
	}
	for _, p := range n.pending {
		p.Done, p.Err = true, ErrExpired
	}
	n.cons = raft.New(n, n.disk, raft.LAN)
	n.pending = map[string]*Pending{}
	n.reads = map[string]*Read{}
	n.hashes = map[uint64][32]byte{}
	n.stamp, n.round, n.readyTerm, n.status = nil, nil, 0, consensus.Status{}
}

// Form creates the first configuration (the end of a person's init).
func (n *Node) Form(epoch consensus.Epoch, members []consensus.Member) error {
	n.doc = newDoc(epoch)
	ref := n.snapshot()
	return n.cons.Start(consensus.Start{Epoch: epoch, Self: n.ID, Members: members, Snapshot: ref, Force: true})
}

// Crash drops everything not persisted; Restart resumes from the log.
func (n *Node) Crash() { n.cons.Stop(); n.volatile() }

// Restart starts the consensus plugin again from its log and the applied
// index the kernel kept.
func (n *Node) Restart() error {
	return n.cons.Start(consensus.Start{Epoch: n.doc.Epoch, Self: n.ID, Applied: n.doc.Applied})
}

// Woke is called when the machine wakes; with a sleep-counting clock the
// stamp's age is still right and nothing is discarded.
func (n *Node) Woke() {}

// Doc returns the applied document (read-only for callers).
func (n *Node) Doc() *Doc { return n.doc }

// Consensus is the plugin's status.
func (n *Node) Consensus() consensus.Status { return n.cons.Status() }

// Role is this Node's role in the group it knows.
func (n *Node) Role() consensus.Role { return n.Consensus().Role }

// Ready reports whether this Node leads and has applied an entry of its
// own term, so it may serve reads and act on pending work.
func (n *Node) Ready() bool {
	s := n.cons.Status()
	return s.Leads && n.readyTerm == s.Term
}

// Tick advances the plugin by one tick and runs the kernel's periodic
// work.
func (n *Node) Tick() {
	n.ticks++
	n.cons.Tick()
	if n.ticks%gossipEvery == 0 {
		n.gossipStatus()
		n.resendRestrictions()
		n.witnessHandOver()
	}
	if n.ticks%stampEvery == 0 {
		n.refreshStamp()
	}
	n.expire()
}

// expire answers writes and reads past their deadline, so lost
// proposals never hold a slot.
func (n *Node) expire() {
	now := n.net.Now()
	for op, p := range n.pending {
		if now > p.deadline {
			p.Done, p.Err = true, ErrExpired
			delete(n.pending, op)
		}
	}
	for c, r := range n.reads {
		if now > r.deadline {
			r.Done, r.Err = true, ErrExpired
			delete(n.reads, c)
		}
	}
}

// Write proposes a command; the answer is what applying it produced. A
// retry under the same op re-sends; the same op with another payload is
// an op_conflict.
func (n *Node) Write(c Command) (*Pending, error) {
	dig := c.digest()
	p, ok := n.pending[c.Op]
	if ok && p.digest != dig {
		return &Pending{Op: c.Op, Done: true, Result: Result{Code: OpConflict, Digest: dig}}, nil
	}
	if !ok && len(n.pending) >= maxPending {
		return nil, errors.New("drill: too many writes in flight")
	}
	if !ok {
		// Registered first: a single voter commits inside Propose.
		p = &Pending{Op: c.Op, digest: dig}
		n.pending[c.Op] = p
	}
	p.deadline = n.net.Now() + waitFor
	if err := n.cons.Propose(c.encode()); err != nil {
		if !p.Done {
			delete(n.pending, c.Op)
		}
		if errors.Is(err, consensus.ErrStopped) {
			return nil, consensus.ErrNoQuorum
		}
		return nil, err
	}
	return p, nil
}

// Host side of consensus/1.

func (n *Node) Fetch(from uint64, ref consensus.SnapshotRef) error {
	if _, ok := n.blobs[ref.Digest]; ok {
		return nil
	}
	body, err := n.fetch(from, ref.Digest)
	if err != nil {
		return err
	}
	n.keepBlob(ref.Digest, body)
	return nil
}

// keepBlob stores a snapshot blob, keeping the two most recent.
func (n *Node) keepBlob(d [32]byte, body []byte) {
	n.blobOrder = append(slices.DeleteFunc(n.blobOrder, func(x [32]byte) bool { return x == d }), d)
	n.blobs[d] = body
	for len(n.blobOrder) > 2 {
		delete(n.blobs, n.blobOrder[0])
		n.blobOrder = n.blobOrder[1:]
	}
}

func (n *Node) Send(to uint64, msg []byte) { n.net.Send(n.ID, to, msg) }

func (n *Node) Status(s consensus.Status) { n.status = s }

// Committed applies entries in order, skipping any index already applied.
func (n *Node) Committed(entries []consensus.Entry) {
	for _, e := range entries {
		if e.Index <= n.doc.Applied {
			continue
		}
		n.doc.Applied = e.Index
		if s := n.cons.Status(); s.Leads && e.Term == s.Term {
			n.readyTerm = e.Term
		}
		if c, ok := decodeCommand(e.Data); ok {
			res := n.doc.apply(e.Index, c)
			if p, ok := n.pending[c.Op]; ok {
				if p.digest != c.digest() {
					// Another payload took the op first.
					res = Result{Code: OpConflict, Digest: p.digest}
				}
				p.Done, p.Result = true, res
				delete(n.pending, c.Op)
			}
		}
		if e.Index%hashEvery == 0 {
			n.remember()
		}
	}
	n.serveReads()
	n.maybeSnapshot()
}

// maybeSnapshot takes a snapshot every SnapEvery entries, and after every
// membership change: raft refuses a snapshot whose configuration does not
// hold the receiver, so a member just added could not catch up from an
// older one.
func (n *Node) maybeSnapshot() {
	conf := fmt.Sprint(n.cons.Members())
	if n.doc.Applied-n.lastSnap < n.SnapEvery && conf == n.snapConf {
		return
	}
	ref := n.snapshot()
	if err := n.cons.Compact(ref); err == nil {
		n.lastSnap, n.snapConf = ref.Index, conf
	}
}

func (n *Node) remember() {
	n.hashes[n.doc.Applied] = n.doc.Hash()
	if len(n.hashes) > keptHashes {
		delete(n.hashes, slices.Min(mapKeys(n.hashes)))
	}
}

// snapshot writes the document as a blob and returns its ref; only the
// last two are kept.
func (n *Node) snapshot() consensus.SnapshotRef {
	body := n.doc.encode()
	d := sha256.Sum256(body)
	n.keepBlob(d, body)
	return consensus.SnapshotRef{Epoch: n.doc.Epoch, Index: n.doc.Applied, Digest: d}
}

// Install makes a staged snapshot the document; the plugin calls it only
// for a snapshot raft accepted.
func (n *Node) Install(ref consensus.SnapshotRef) error {
	body, ok := n.blobs[ref.Digest]
	if !ok {
		return errors.New("drill: snapshot not staged")
	}
	d, err := decodeDoc(body)
	if err != nil || d.Applied != ref.Index || d.Epoch != ref.Epoch {
		return errors.New("drill: snapshot does not match its ref")
	}
	n.doc = d
	n.lastSnap = ref.Index
	n.installs++
	if d.Applied%hashEvery == 0 {
		n.remember()
	}
	return nil
}

var errUnreachable = errors.New("drill: peer unreachable")

func (n *Node) fetch(from uint64, digest [32]byte) ([]byte, error) {
	peer := n.peer(from)
	if peer == nil {
		return nil, errUnreachable
	}
	body, ok := peer.blobs[digest]
	if !ok || sha256.Sum256(body) != digest {
		return nil, errors.New("drill: blob missing")
	}
	return body, nil
}

func (n *Node) peer(id uint64) *Node {
	for _, p := range n.net.Reachable(n.ID) {
		if p.ID == id {
			return p
		}
	}
	return nil
}

func mapKeys[K comparable, V any](m map[K]V) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
