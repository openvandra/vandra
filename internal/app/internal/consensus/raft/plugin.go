// Package raft is the shipped consensus plugin, on etcd's raft library.
// It carries no transport and no state machine of its own: messages go
// through the host, the kernel applies what is committed.
package raft

import (
	"encoding/binary"
	"errors"
	"slices"

	etcdraft "go.etcd.io/raft/v3"
	pb "go.etcd.io/raft/v3/raftpb"
	"google.golang.org/protobuf/proto"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// Timing in ticks of 200 ms. Raft randomises the election timeout over
// [Election, 2*Election), so 10 gives 2–4 s; a group that reaches its
// members only through a relay uses 30 (6–12 s).
type Timing struct {
	Election  int
	Heartbeat int
}

// LAN is the timing for members that reach each other directly.
var LAN = Timing{Election: 10, Heartbeat: 1}

// Plugin is one member's raft instance.
type Plugin struct {
	host   consensus.Host
	disk   *Disk
	timing Timing

	rn    *etcdraft.RawNode
	self  uint64
	conf  *pb.ConfState
	group string
	// appended is the last entry this member appended to its log.
	appended consensus.Proposed
}

// New returns a stopped plugin over its directory.
func New(host consensus.Host, disk *Disk, timing Timing) *Plugin {
	return &Plugin{host: host, disk: disk, timing: timing}
}

var _ consensus.Plugin = (*Plugin)(nil)

// Start begins a configuration (first start or Force) or resumes the one
// on disk.
func (p *Plugin) Start(s consensus.Start) error {
	if s.Force || p.disk.empty() {
		if err := p.format(s); err != nil {
			return err
		}
	}
	_, cs, err := p.disk.storage.InitialState()
	if err != nil {
		return err
	}
	first, _ := p.disk.storage.FirstIndex()
	applied := max(s.Applied, first-1)
	rn, err := etcdraft.NewRawNode(&etcdraft.Config{
		ID:                        s.Self,
		ElectionTick:              p.timing.Election,
		HeartbeatTick:             p.timing.Heartbeat,
		Storage:                   p.disk.storage,
		Applied:                   applied,
		MaxSizePerMsg:             consensus.MaxMessageSize / 4,
		MaxInflightMsgs:           consensus.QueuePerPeer / 4,
		MaxUncommittedEntriesSize: 4 << 20,
		CheckQuorum:               true,
		PreVote:                   true,
		ReadOnlyOption:            etcdraft.ReadOnlySafe,
		StepDownOnRemoval:         true,
		Logger:                    quiet{},
	})
	if err != nil {
		return err
	}
	p.rn, p.self, p.conf, p.group = rn, s.Self, cs, s.Group
	p.publish()
	return nil
}

// format discards the log and starts from the snapshot with exactly the
// members given.
func (p *Plugin) format(s consensus.Start) error {
	ref := s.Snapshot
	ref.Members = s.Members
	ref.Epoch = s.Epoch
	if ref.Term == 0 && ref.Index > 0 {
		ref.Term = 1
	}
	st := etcdraft.NewMemoryStorage()
	cs := &pb.ConfState{}
	roles := map[uint64]consensus.Role{}
	for _, m := range s.Members {
		roles[m.ID] = m.Role
		if m.Role.Votes() {
			cs.Voters = append(cs.Voters, m.ID)
		} else {
			cs.Learners = append(cs.Learners, m.ID)
		}
	}
	snap := &pb.Snapshot{
		Data:     consensus.MarshalRef(ref),
		Metadata: &pb.SnapshotMetadata{Index: new(ref.Index), Term: new(ref.Term), ConfState: cs},
	}
	if err := st.ApplySnapshot(snap); err != nil {
		return err
	}
	if err := st.SetHardState(&pb.HardState{Term: new(ref.Term), Commit: new(ref.Index)}); err != nil {
		return err
	}
	*p.disk = Disk{storage: st, epoch: s.Epoch, roles: roles}
	return nil
}

// Stop drops everything not on disk, as a crash would.
func (p *Plugin) Stop() { p.rn = nil }

func (p *Plugin) running() bool { return p.rn != nil }

func (p *Plugin) Tick() {
	if !p.running() {
		return
	}
	p.rn.Tick()
	p.process()
}

// Recv steps a message from the same plugin on another member. Messages
// of another epoch are ignored; a snapshot's blob is fetched before raft
// sees it, and installed only once raft accepts it.
func (p *Plugin) Recv(from uint64, msg []byte) {
	if !p.running() || len(msg) < 16 {
		return
	}
	ep := consensus.Epoch{N: binary.BigEndian.Uint64(msg), Node: binary.BigEndian.Uint64(msg[8:])}
	if ep != p.disk.epoch {
		return
	}
	m := &pb.Message{}
	if proto.Unmarshal(msg[16:], m) != nil {
		return
	}
	if m.GetType() == pb.MsgSnap {
		ref, err := consensus.UnmarshalRef(m.GetSnapshot().GetData())
		if err != nil || ref.Epoch != p.disk.epoch {
			return
		}
		if p.host.Fetch(from, ref) != nil {
			return
		}
	}
	_ = p.rn.Step(m)
	p.process()
}

// Propose appends entry on the leader, which answers where; a follower
// forwards it and answers nothing. Calls come from one goroutine, so the
// last entry the leader appended is this one.
func (p *Plugin) Propose(entry []byte) (consensus.Proposed, error) {
	if !p.running() {
		return consensus.Proposed{}, consensus.ErrStopped
	}
	if len(entry) > consensus.MaxEntrySize {
		return consensus.Proposed{}, errors.New("consensus: entry over 64 KiB")
	}
	leads := p.rn.BasicStatus().RaftState == etcdraft.StateLeader
	if err := p.rn.Propose(entry); err != nil {
		return consensus.Proposed{}, p.dropped(err)
	}
	p.process()
	if !leads {
		return consensus.Proposed{}, nil
	}
	return p.appended, nil
}

func (p *Plugin) dropped(err error) error {
	if errors.Is(err, etcdraft.ErrProposalDropped) {
		if p.rn.BasicStatus().Lead == etcdraft.None {
			return consensus.ErrNoQuorum
		}
		return consensus.ErrNotLeader
	}
	return err
}

func (p *Plugin) ReadIndex(ctx []byte) error {
	if !p.running() {
		return consensus.ErrStopped
	}
	if p.rn.BasicStatus().Lead == etcdraft.None {
		return consensus.ErrNoQuorum
	}
	p.rn.ReadIndex(ctx)
	p.process()
	return nil
}

// Change proposes one membership change; the role travels in the
// context so every member knows which voter is the witness.
func (p *Plugin) Change(c consensus.Change) error {
	if !p.running() {
		return consensus.ErrStopped
	}
	if p.rn.BasicStatus().RaftState != etcdraft.StateLeader {
		return consensus.ErrNotLeader
	}
	typ := pb.ConfChangeAddNode
	switch {
	case c.Remove:
		typ = pb.ConfChangeRemoveNode
	case c.Role == consensus.Learner:
		typ = pb.ConfChangeAddLearnerNode
	}
	cc := &pb.ConfChangeV2{
		Changes: []*pb.ConfChangeSingle{{Type: typ.Enum(), NodeId: new(c.Node)}},
		Context: []byte{byte(c.Role)},
	}
	if err := p.rn.ProposeConfChange(cc); err != nil {
		return p.dropped(err)
	}
	p.process()
	return nil
}

func (p *Plugin) Transfer(to uint64) error {
	if !p.running() {
		return consensus.ErrStopped
	}
	p.rn.TransferLeader(to)
	p.process()
	return nil
}

// Compact records that the kernel's snapshot at ref.Index is durable and
// drops the log before it. The plugin fills in term and members.
func (p *Plugin) Compact(ref consensus.SnapshotRef) error {
	st := p.disk.storage
	term, err := st.Term(ref.Index)
	if err != nil {
		return err
	}
	ref.Term, ref.Epoch, ref.Members = term, p.disk.epoch, p.members()
	if _, err := st.CreateSnapshot(ref.Index, p.conf, consensus.MarshalRef(ref)); err != nil {
		return err
	}
	return st.Compact(ref.Index)
}

// Members is the configuration last applied, with each member's role.
func (p *Plugin) Members() []consensus.Member {
	if p.conf == nil {
		return nil
	}
	return p.members()
}

func (p *Plugin) members() []consensus.Member {
	var ms []consensus.Member
	for _, id := range slices.Concat(p.conf.GetVoters(), p.conf.GetLearners()) {
		ms = append(ms, consensus.Member{ID: id, Role: p.disk.roles[id]})
	}
	return ms
}

// Tail pages through the entries held beyond from, committed or not.
func (p *Plugin) Tail(from uint64, limit int) ([]consensus.Entry, uint64) {
	st := p.disk.storage
	if st == nil {
		return nil, 0
	}
	first, _ := st.FirstIndex()
	last, _ := st.LastIndex()
	lo := max(from+1, first)
	if lo > last {
		return nil, 0
	}
	hi := min(last+1, lo+uint64(limit))
	ents, err := st.Entries(lo, hi, consensus.MaxMessageSize)
	if err != nil {
		return nil, 0
	}
	out := make([]consensus.Entry, 0, len(ents))
	for _, e := range ents {
		if e.GetType() == pb.EntryNormal && len(e.GetData()) > 0 {
			out = append(out, consensus.Entry{Index: e.GetIndex(), Term: e.GetTerm(), Data: e.GetData()})
		}
	}
	next := uint64(0)
	if n := ents[len(ents)-1].GetIndex(); n < last {
		next = n
	}
	return out, next
}

func (p *Plugin) Status() consensus.Status {
	if !p.running() {
		return consensus.Status{Epoch: p.disk.epoch, Role: p.disk.roles[p.self]}
	}
	bs := p.rn.BasicStatus()
	return consensus.Status{
		Epoch:  p.disk.epoch,
		Term:   bs.GetTerm(),
		Leader: bs.Lead,
		Role:   p.disk.roles[p.self],
		Leads:  bs.RaftState == etcdraft.StateLeader,
		Commit: bs.GetCommit(),
	}
}

func (p *Plugin) Progress() map[uint64]uint64 {
	out := map[uint64]uint64{}
	if !p.running() {
		return out
	}
	for id, pr := range p.rn.Status().Progress {
		out[id] = pr.Match
	}
	return out
}

func (p *Plugin) publish() { p.host.Status(p.Status()) }

// process drains Ready: persist, send, deliver committed entries, answer
// reads.
func (p *Plugin) process() {
	for p.running() && p.rn.HasReady() {
		rd := p.rn.Ready()
		st := p.disk.storage
		if !etcdraft.IsEmptySnap(rd.Snapshot) && !p.install(rd.Snapshot) {
			return
		}
		_ = st.Append(rd.Entries)
		if n := len(rd.Entries); n > 0 {
			p.appended = consensus.Proposed{Index: rd.Entries[n-1].GetIndex(), Term: rd.Entries[n-1].GetTerm()}
		}
		if !etcdraft.IsEmptyHardState(rd.HardState) {
			_ = st.SetHardState(rd.HardState)
		}
		for _, m := range rd.Messages {
			p.send(m)
		}
		p.commit(rd.CommittedEntries)
		for _, rs := range rd.ReadStates {
			p.host.ReadIndex(rs.RequestCtx, rs.Index)
		}
		if rd.SoftState != nil || rd.HardState != nil {
			p.publish()
		}
		if p.rn == nil {
			return
		}
		p.rn.Advance(rd)
	}
}

// install applies a snapshot raft accepted: the kernel's state first,
// then the log. A staged blob that no longer installs stops the plugin,
// as a failed disk would.
func (p *Plugin) install(snap *pb.Snapshot) bool {
	ref, err := consensus.UnmarshalRef(snap.GetData())
	if err == nil {
		err = p.host.Install(ref)
	}
	if err == nil {
		err = p.disk.storage.ApplySnapshot(snap)
	}
	if err != nil {
		p.Stop()
		return false
	}
	p.conf = snap.GetMetadata().GetConfState()
	p.disk.roles = map[uint64]consensus.Role{}
	for _, mem := range ref.Members {
		p.disk.roles[mem.ID] = mem.Role
	}
	return true
}

func (p *Plugin) send(m *pb.Message) {
	b, err := proto.Marshal(m)
	if err != nil {
		return
	}
	env := binary.BigEndian.AppendUint64(nil, p.disk.epoch.N)
	env = binary.BigEndian.AppendUint64(env, p.disk.epoch.Node)
	p.host.Send(m.GetTo(), append(env, b...))
	if m.GetType() == pb.MsgSnap {
		// Delivery is the host's; a snapshot the receiver could not
		// install is followed by a rejected append and sent again.
		p.rn.ReportSnapshot(m.GetTo(), etcdraft.SnapshotFinish)
	}
}

func (p *Plugin) commit(ents []*pb.Entry) {
	if len(ents) == 0 {
		return
	}
	out := make([]consensus.Entry, 0, len(ents))
	for _, e := range ents {
		var data []byte
		switch e.GetType() {
		case pb.EntryNormal:
			data = e.GetData()
		case pb.EntryConfChangeV2:
			cc := &pb.ConfChangeV2{}
			if proto.Unmarshal(e.GetData(), cc) == nil {
				p.conf = p.rn.ApplyConfChange(cc)
				p.applyRoles(cc)
			}
		case pb.EntryConfChange:
			cc := &pb.ConfChange{}
			if proto.Unmarshal(e.GetData(), cc) == nil {
				p.conf = p.rn.ApplyConfChange(cc)
			}
		}
		out = append(out, consensus.Entry{Index: e.GetIndex(), Term: e.GetTerm(), Data: data})
	}
	p.host.Committed(out)
}

func (p *Plugin) applyRoles(cc *pb.ConfChangeV2) {
	role := consensus.Voter
	if len(cc.GetContext()) == 1 {
		role = consensus.Role(cc.GetContext()[0])
	}
	for _, c := range cc.GetChanges() {
		if c.GetType() == pb.ConfChangeRemoveNode {
			delete(p.disk.roles, c.GetNodeId())
			continue
		}
		p.disk.roles[c.GetNodeId()] = role
	}
}
