package group

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

// cutStore models both an aborted transaction and a durable transaction
// whose completion never reached the caller.
type cutStore struct {
	Store
	committed bool
}

func (s cutStore) Update(ctx context.Context, fn func(registrar.Tx) error) error {
	if s.committed {
		if err := s.Store.Update(ctx, fn); err != nil {
			return err
		}
	}
	return errors.New("injected store interruption")
}

func TestRecoveryTransactionBoundary(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprint(committed), func(t *testing.T) {
			w := newNet(t, nodeA)
			w.form(voter(nodeA))
			n := w.nodes[nodeA]
			n.cfg.LoadLocal = n.cfg.Store.Load
			n.cfg.Peers = func() []uint64 { return nil }
			n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, ErrEvidence }
			w.cfgs[nodeA] = n.cfg
			old := n.m.Epoch
			ctx := context.Background()
			p, err := n.PreviewRecovery(ctx, RecoveryRequest{Principal: "person", Op: "cut", Force: true})
			if err != nil {
				t.Fatal(err)
			}
			c, err := n.round(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			if err = c.reserveMembers(ctx, n, "seal"); err != nil {
				t.Fatal(err)
			}
			h := p.Digest()
			d := decision{Plan: p, Signature: ed25519.Sign(n.repair.key, h[:]), Left: []uint64{nodeB}}
			n.cfg.Store = cutStore{n.cfg.Store, committed}
			if err = n.stage(ctx, d, c.image, c.cut, c.audit, nil); err == nil || !n.Stopped() {
				t.Fatal("ambiguous store success")
			}
			w.crash(nodeA)
			w.restart(nodeA)
			restored := w.nodes[nodeA]
			if committed {
				audit, err := os.ReadFile(filepath.Join(restored.cfg.Dir, "lost-operations"))
				if err != nil || sha256.Sum256(audit) != p.Survivors[0].Audit {
					t.Fatal("lost recovery audit", err)
				}
				if restored.m.Epoch != p.Epoch || restored.repair.installed == nil || len(restored.repair.installed.Left) != 1 || restored.Fresh() {
					t.Fatal("incomplete transition")
				}
			} else if restored.m.Epoch != old || restored.repair.installed != nil {
				t.Fatal("uncommitted WAL became active")
			}
		})
	}
}

func TestRecoveryRejectsBrokenPages(t *testing.T) {
	w := newNet(t, nodeA)
	n := w.nodes[nodeA]
	nonce := newIncarnation()
	body := []byte("evidence")
	for _, r := range []reply{{Nonce: nonce}, {Nonce: nonce, Data: body, Offset: 1, End: true}, {Nonce: nonce, Data: body[:2], End: true}, {Nonce: newIncarnation(), Data: body, End: true}, {Nonce: nonce, Data: append(body, 0), End: true}, {Nonce: nonce, Failed: true}} {
		n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return json.Marshal(r) }
		if _, err := n.pages(context.Background(), nodeB, request{Kind: "held", Nonce: nonce}, sha256.Sum256(body), len(body)); !errors.Is(err, ErrEvidence) {
			t.Fatal(err)
		}
	}
	calls := 0
	n.cfg.Exchange = func(ctx context.Context, _ uint64, _ []byte) ([]byte, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("lost response")
		}
		return json.Marshal(reply{Nonce: nonce, Data: body, End: true})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := n.pages(ctx, nodeB, request{Kind: "held", Nonce: nonce}, sha256.Sum256(body), len(body)); err != nil || calls != 2 {
		t.Fatal(calls, err)
	}
}

func TestRecoveryDoubleFullRestart(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.Load
	w.cfgs[nodeA] = n.cfg
	res := n.m.Apply(n.m.Applied+1, registrar.Proposal{Principal: "person", Op: "install", Command: registrar.Command{Kind: registrar.KindInstance, Key: "instance/x", Instance: "x", Generation: "g", Value: []byte(`{"id":"x","generation":"g"}`)}})
	if res.Err() != nil {
		t.Fatal(res)
	}
	if err := n.cfg.Store.Update(context.Background(), n.m.Save); err != nil {
		t.Fatal(err)
	}
	n.publishApplied()
	var h registrar.Restrictions
	r := registrar.Restriction{Instance: "x", Generation: "g", Origin: "owner", Effect: "revoke", Hi: 1}
	for i := range registrar.MaxRestrictions {
		r.Permission = fmt.Sprint("perm", i)
		if code := h.Hold(r); code != registrar.CodeOK {
			t.Fatal(code)
		}
	}
	if err := n.persistHeld(h); err != nil {
		t.Fatal(err)
	}
	r.Permission = "one-more"
	got, err := n.Take(r, res.Revision)
	if err != nil || got.Effect != "isolate" {
		t.Fatal(got, err)
	}
	w.crash(nodeA)
	w.restart(nodeA)
	n = w.nodes[nodeA]
	if !n.Restricted("x", "g", "perm1", map[string]uint64{"owner": 1}) {
		t.Fatal("isolation lost")
	}
	r.Permission = "another"
	if _, err = n.Take(r, res.Revision); !errors.Is(err, registrar.ErrStaleInstance) {
		t.Fatal("accepted stale revision", err)
	}
	if got, err = n.Take(r, n.AppliedEntry("instance/x").Revision); err != nil || got.Effect != "isolate" || n.local.held.Cells["x/g"].Origins["owner"].Permission != "one-more" {
		t.Fatal(got, err)
	}
}

func TestRecoveryCancelPinnedReader(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.Load
	n.cfg.Peers = func() []uint64 { return nil }
	n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, ErrEvidence }
	stalled := stalledTail{n.cons, n.cons.(tailSource), make(chan struct{}), make(chan struct{})}
	n.cons = stalled
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer close(stalled.release)
	outcome := make(chan error, 1)
	go func() {
		_, err := n.PreviewRecovery(ctx, RecoveryRequest{Principal: "person", Op: "cancel", Force: true})
		outcome <- err
	}()
	select {
	case <-stalled.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("reader did not start")
	}
	cancel()
	select {
	case err := <-outcome:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel waited on storage")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.repair.tailWorkers != 1 || n.repair.busy || n.repair.preview != nil {
		t.Fatal("cancel freed the pin or published partial evidence")
	}
}

func TestPendingIsolationSurvivesRestart(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.Load
	n.cfg.Peers = func() []uint64 { return []uint64{nodeB} }
	w.cfgs[nodeA] = n.cfg
	var h registrar.Restrictions
	r := registrar.Restriction{Instance: "x", Origin: fmt.Sprintf("%x", nodeB), Effect: "isolate", Hi: 1}
	for i := range registrar.MaxCells {
		r.Generation = fmt.Sprint(i)
		if code := h.Hold(r); code != registrar.CodeOK {
			t.Fatal(code)
		}
	}
	if err := n.persistHeld(h); err != nil {
		t.Fatal(err)
	}
	r.Generation = "next"
	r.Permission, r.PermissionHi = "read", 1
	msg, err := json.Marshal(restrictionMessage{"x", "next", registrar.Delta{Record: &r}})
	if err != nil {
		t.Fatal(err)
	}
	n.receiveRestriction(nodeB, msg)
	w.crash(nodeA)
	w.restart(nodeA)
	n = w.nodes[nodeA]
	if n.local.pending == nil || !n.Restricted("x", "next", "api.read", nil) {
		t.Fatal("lost pending fence")
	}
	instance := registrar.Command{Kind: registrar.KindInstance, Key: "instance/x", Instance: "x", Generation: "next", Value: []byte(`{"id":"x","generation":"next"}`)}
	rev := n.m.Apply(n.m.Applied+1, registrar.Proposal{Op: "install", Principal: "person", Command: instance}).Revision
	key := registrar.GrantPrefix("x", "next") + "read/all/"
	grant := registrar.Command{Kind: registrar.KindGrant, Key: key, Instance: "x", Generation: "next", IfRevision: rev, Value: []byte(`{"permission":"read"}`)}
	if got := n.m.Apply(n.m.Applied+1, registrar.Proposal{Op: "grant", Principal: "person", Command: grant}); got.Err() != nil {
		t.Fatal(got)
	}
	if err := n.m.FoldRestrictions(registrar.Restrictions{Retired: map[string]bool{"x/0": true}}); err != nil {
		t.Fatal(err)
	}
	n.publishApplied()
	if n.local.view.Get(key).Value != nil || n.local.view.Get("instance/x").Revision.Index != 0 {
		t.Fatal("pending end not visible immediately")
	}
	if n.local.closed() || !n.local.held.Blocked("x", "next") {
		t.Fatal("pending denial did not move into freed slot")
	}
	w.crash(nodeA)
	w.restart(nodeA)
	n = w.nodes[nodeA]
	if n.local.pending != nil || !n.local.held.Retired["x/0"] || !n.local.held.Blocked("x", "next") {
		t.Fatal("non-atomic pending drain")
	}
}

func TestCheckpointAfterTruncatedLineage(t *testing.T) {
	w, _, d := sealedGroup(t)
	n := w.nodes[nodeB]
	ctx := context.Background()
	link := d.Plan
	p := link
	p.Lineage = []ancestor{{Epoch: link.Epoch, Creation: link.Digest(), Base: link.Base}}
	for i := 1; i < 64; i++ {
		p.Lineage = append(p.Lineage, ancestor{Epoch: consensus.Epoch{N: link.Epoch.N + uint64(i), Node: nodeA}, Creation: digest(i)})
	}
	p.Predecessor = p.Lineage[63].Epoch
	p.Epoch.N = p.Predecessor.N + 1
	p.Survivors = []Survivor{{Node: p.Source, Applied: p.Base, Epoch: p.Predecessor, Lineage: p.Lineage}}
	h := p.Digest()
	decision := decision{Plan: p, Signature: ed25519.Sign(w.nodes[nodeA].repair.key, h[:])}
	a, err := n.fenceFor(ctx, decision, n.incarnation, n.cfg.RosterVersion())
	if err != nil || !a.Manual {
		t.Fatal("unverified ancestry accepted", err)
	}
	w.crash(nodeB)
	w.restart(nodeB)
	n = w.nodes[nodeB]
	proof := Checkpoint{Local: n.ancestry()[0].Creation, Remote: h}
	if err := n.ResolveCheckpoint(ctx, "owner", proof); !errors.Is(err, ErrEvidence) || !n.repair.fence.Manual {
		t.Fatal(err)
	}
	proof.RemoteLinks = []RecoveryPlan{link}
	if err := n.ResolveCheckpoint(ctx, "owner", proof); err != nil {
		t.Fatal(err)
	}
	w.crash(nodeB)
	w.restart(nodeB)
	resumed := w.nodes[nodeB].repair.fence
	if resumed == nil || resumed.Manual || resumed.Checkpoint != digest(proof) || resumed.Raft != a.Raft {
		t.Fatal("invalid checkpoint resume")
	}
}

type replacedTail struct {
	consensus.Plugin
	tailSource
	version uint64
	op      string
	rewrite bool
}

func (s *replacedTail) PinTail() (uint64, func(uint64, int) ([]consensus.Entry, uint64, error)) {
	return s.version, func(from uint64, _ int) ([]consensus.Entry, uint64, error) {
		p := registrar.Proposal{Principal: "person", Op: s.op, Command: put("key", "sensitive-payload")}
		page := []consensus.Entry{{Index: from + 1, Term: 1, Data: p.Encode()}}
		if s.rewrite {
			s.version++
			s.op = "second"
			s.rewrite = false
		}
		return page, 0, nil
	}
}

func TestTailRewriteRejectsCutAndAuditsNewOperation(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cons = &replacedTail{n.cons, n.cons.(tailSource), 1, "before", true}
	capture := func() (*probeImage, error) { return n.capture(context.Background(), nodeA, newIncarnation(), "") }
	if _, err := capture(); !errors.Is(err, ErrChanged) || n.repair.probe != nil {
		t.Fatal("accepted rewritten tail", err)
	}
	snapshot, err := capture()
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(snapshot.audit), []byte("\n"))
	var lost lossRecord
	if len(lines) != 2 || json.Unmarshal(lines[1], &lost) != nil || lost.Op != "second" || lost.Index != snapshot.cut.Applied+1 || bytes.Contains(snapshot.audit, []byte("sensitive-payload")) {
		t.Fatal("incorrect loss record")
	}
}

func TestRecoveryOfflineEndRestart(t *testing.T) {
	for _, limit := range []int{registrar.MaxOrdinary, registrar.MaxRestrictions} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) { offlineEndRestart(t, limit) })
	}
}
func offlineEndRestart(t *testing.T, limit int) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.Load
	instance := registrar.Command{Kind: registrar.KindInstance, Key: "instance/x", Instance: "x", Generation: "g", Value: []byte(`{"id":"x","generation":"g"}`)}
	rev := n.m.Apply(n.m.Applied+1, registrar.Proposal{Op: "install", Principal: "person", Command: instance}).Revision
	key := registrar.GrantPrefix("x", "g") + "next/all/"
	grant := registrar.Command{Kind: registrar.KindGrant, Key: key, Instance: "x", Generation: "g", IfRevision: rev, Value: []byte(`{"permission":"next"}`)}
	if got := n.m.Apply(n.m.Applied+1, registrar.Proposal{Op: "grant", Principal: "person", Command: grant}); got.Err() != nil {
		t.Fatal(got)
	}
	if err := n.cfg.Store.Update(context.Background(), n.m.Save); err != nil {
		t.Fatal(err)
	}
	n.publishApplied()
	var h registrar.Restrictions
	r := registrar.Restriction{Instance: "x", Generation: "g", Origin: n.Origin(), Effect: "revoke", Hi: 1}
	for i := range limit {
		r.Permission = fmt.Sprint(i)
		if h.Hold(r) != registrar.CodeOK {
			t.Fatal(i)
		}
	}
	if err := n.persistHeld(h); err != nil {
		t.Fatal(err)
	}
	r.Permission = "next"
	if got, err := n.Take(r, rev); err != nil || (!got.End && got.PermissionHi == 0) {
		t.Fatal(got, err)
	}
	n.Stop()
	restored, err := New(context.Background(), n.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if restored.AppliedEntry(key).Value != nil || restored.AppliedEntry(instance.Key).Revision == rev {
		t.Fatal("offline end lost")
	}
}

func TestRecoveryPreparingRestartAndDelayedSeal(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	ctx := context.Background()
	n.cfg.LoadLocal = n.cfg.Store.Load
	n.cfg.Peers = func() []uint64 { return nil }
	n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, ErrEvidence }
	p, err := n.PreviewRecovery(ctx, RecoveryRequest{Principal: "person", Op: "prepare", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	p.Members = append(p.Members, member(nodeB, consensus.Learner))
	if err = n.prepare(ctx, p); err != nil {
		t.Fatal(err)
	}
	n.Stop()
	restored, err := New(ctx, n.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if restored.repair.preparing == nil || !restored.repair.preparing.Aborting {
		t.Fatal("missing abort")
	}
	restored.retryAbort()
	if restored.repair.preparing != nil || !restored.repair.reservations[nodeA].Aborted {
		t.Fatal("abort did not close pin")
	}
	restored.retryAbort()
	if len(restored.repair.abortQueue) != 1 {
		t.Fatal("lost remote abort")
	}
	if _, err := restored.nextSerial(ctx); err != nil {
		t.Fatal(err)
	}
	r := restored.repair.reservations[nodeA]
	r.Aborted = false
	if _, err := restored.reserve(ctx, nodeA, request{Kind: "seal", Reservation: r}); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
}
func TestRecoveryProbeRejectionIsNotSilence(t *testing.T) {
	w := newNet(t, nodeA)
	n := w.nodes[nodeA]
	n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, consensus.ErrBusy }
	result := n.probePeers(context.Background(), []uint64{nodeB}, newIncarnation(), newIncarnation())[0]
	if result.err == nil || result.silent {
		t.Fatal(result)
	}
}

func TestRecoveryForkReceipts(t *testing.T) {
	e := consensus.Epoch{N: 2, Node: nodeA}
	m := registrar.NewMachine(e)
	m.Skip(8)
	m.Apply(9, registrar.Proposal{Principal: "p", Op: "fork-only", Command: registrar.Command{Kind: registrar.KindPut, Key: "x", Value: []byte("value")}})
	p := probeImage{source: Survivor{Node: nodeA, Epoch: e, Applied: 9, Lineage: []ancestor{{Epoch: e, Base: 5}}}, image: m.Encode()}
	if err := p.auditFork(RecoveryPlan{Epoch: consensus.Epoch{N: 3, Node: nodeB}}); err != nil || !bytes.Contains(p.audit, []byte("fork-only")) || !bytes.Contains(p.audit, []byte(`"Through":8`)) {
		t.Fatal(string(p.audit), err)
	}
}

func TestRecoveryPolicyAtUse(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.Load
	instance := registrar.Command{Kind: registrar.KindInstance, Key: "instance/x", Instance: "x", Generation: "g", Value: []byte(`{"id":"x","generation":"g"}`)}
	rev := n.m.Apply(n.m.Applied+1, registrar.Proposal{Op: "install", Principal: "person", Command: instance}).Revision
	key := registrar.GrantPrefix("x", "g") + "api.read/all/"
	for i, expiry := range []int64{0, 1} {
		grant := registrar.Command{Kind: registrar.KindGrant, Key: key, Instance: "x", Generation: "g", IfRevision: rev, Value: []byte(fmt.Sprintf(`{"permission":"api.read","expires_ms":%d}`, expiry))}
		gr := n.m.Apply(n.m.Applied+1, registrar.Proposal{Op: fmt.Sprint(i), Principal: "person", Command: grant})
		if gr.Err() != nil {
			t.Fatal(gr)
		}
		n.publishApplied()
		if got := n.Policy(key, gr.Revision, rev, false); (got == registrar.Allowed) != (expiry == 0) {
			t.Fatal(got)
		}
	}
}

func TestRecoveryForkBoundary(t *testing.T) {
	common := ancestor{Epoch: consensus.Epoch{N: 1, Node: nodeA}}
	branch := ancestor{Epoch: consensus.Epoch{N: 2, Node: nodeB}, Base: 4}
	for _, line := range [][]ancestor{{common}, {common, {Epoch: consensus.Epoch{N: 2, Node: nodeA}, Base: 4}, {Epoch: consensus.Epoch{N: 3, Node: nodeA}, Base: 8}}} {
		if len(line) > 1 {
			branch.Base = 10
		}
		e := line[len(line)-1].Epoch
		m := registrar.NewMachine(e)
		m.Skip(5)
		m.Apply(6, registrar.Proposal{Principal: "p", Op: "lost", Command: registrar.Command{Kind: registrar.KindPut, Key: "x", Value: []byte("v")}})
		m.Skip(9)
		p := probeImage{source: Survivor{Epoch: e, Lineage: line, Applied: 9}, image: m.Encode()}
		if err := p.auditFork(RecoveryPlan{Predecessor: branch.Epoch, Lineage: []ancestor{common, branch}, Base: 10}); err != nil || !bytes.Contains(p.audit, []byte(`"Index":5`)) || !bytes.Contains(p.audit, []byte(`"lost"`)) {
			t.Fatal(err, string(p.audit))
		}
	}
}

func TestRecoverySupersededUnready(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.Load
	n.cfg.Peers = func() []uint64 { return nil }
	n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, ErrEvidence }
	r := RecoveryResult{Request: RecoveryRequest{Principal: "person", Op: "old"}, Completed: time.Now().UnixMilli(), Epoch: consensus.Epoch{N: 1, Node: nodeB}}
	n.repair.history = map[opKey]RecoveryResult{r.key(): r}
	if e, err := n.ExecuteRecovery(context.Background(), r.Request, r.Digest); e != r.Epoch || !errors.Is(err, ErrChanged) {
		t.Fatal(e, err)
	}
}

// The harness stores both collections in one map. Read only registrar
// buckets on the machine load, keeping authority in the local read.
type joinMachineStore struct{ Store }

func (s joinMachineStore) Load(ctx context.Context) (map[string][]byte, error) {
	rows, err := s.Store.Load(ctx)
	for k := range rows {
		if k != "meta" && !strings.Contains(k, "/") {
			delete(rows, k)
		}
	}
	return rows, err
}

func TestRecoveryFreshJoinRoot(t *testing.T) {
	w := newNet(t, nodeA, nodeB)
	w.form(voter(nodeA), member(nodeB, consensus.Learner))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.Load
	n.cfg.Store = joinMachineStore{n.cfg.Store}
	n.repair.installed = &decision{Removed: true}
	n.cfg.Dir = n.epochDir(n.m.Epoch)
	r := registrar.Restriction{Instance: "x", Generation: "g", Origin: "a", Effect: "purge", Hi: 1}
	applied := registrar.Restrictions{Retired: map[string]bool{"x/g": true}}
	revoke := registrar.Restriction{Instance: "y", Generation: "g", Origin: "a", Effect: "revoke", Permission: "read", Hi: 1}
	disable := registrar.Restriction{Instance: "z", Generation: "g", Origin: "a", Effect: "disable", Hi: 2}
	isolation := registrar.Restriction{Instance: "w", Generation: "g", Origin: "a", Effect: "isolate", Hi: 1}
	evidence := registrar.Evidence{Overflow: true, Ended: []string{"1", "2", "3", "4", "5", "6", "7"}}
	if applied.Hold(revoke) != registrar.CodeOK || applied.Hold(disable) != registrar.CodeOK || applied.MergeIsolation("w", "g", evidence, &isolation) != registrar.CodeOK {
		t.Fatal("seed denials")
	}
	if applied.Hold(r) != registrar.CodeOK || n.m.FoldRestrictions(applied) != nil {
		t.Fatal("seed retirement")
	}
	incoming := registrar.NewMachine(n.m.Epoch)
	incoming.Skip(n.m.Applied + 1)
	hash, err := n.snaps.put(incoming.Encode())
	if err != nil {
		t.Fatal(err)
	}
	ref := consensus.SnapshotRef{Epoch: n.m.Epoch, Index: incoming.Applied, Term: 1, Members: n.Members(), Digest: hash}
	if err := n.install(ref); err != ErrEvidence {
		t.Fatal("uncovered retirement", err)
	}
	if err := n.Join(consensus.Epoch{N: 3, Node: nodeB}, []consensus.Member{voter(nodeB), member(nodeA, consensus.Learner)}); err != nil {
		t.Fatal(err)
	}
	id := n.join.Nonce
	if n.cfg.Dir != n.repair.root || n.retired() {
		t.Fatal("stale WAL owner")
	}
	n.Stop()
	if err := n.Start(); err != nil || n.join.Nonce != id {
		t.Fatal(err)
	}
	n.Stop()
	restored, err := New(context.Background(), n.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if restored.local.held.Watermark(revoke) != 1 || restored.local.held.Watermark(disable) != 2 || !restored.local.held.Cells["w/g"].Overflow {
		t.Fatal("lost applied-only denial")
	}
	if !restored.local.held.Retired["x/g"] || restored.local.held.Watermark(r) != 1 {
		t.Fatal("rejoin dropped applied obligations")
	}
	if err = restored.Start(); err != nil || restored.join.Nonce != id {
		t.Fatal(err)
	}
	// The joined group ended w/g ordinarily and never saw its overflow.
	// Its bounded history forgets g after eight further replacements; no
	// permanent tombstone ever covers it, so the denial must stay held and
	// replicate to the group, which then refuses to revive g.
	epoch, members := restored.join.Epoch, restored.join.Members
	divergent := registrar.NewMachine(epoch)
	// It does cover the unrelated retirement the rejoin holds.
	if err := divergent.FoldRestrictions(registrar.Restrictions{Retired: map[string]bool{"x/g": true}}); err != nil {
		t.Fatal(err)
	}
	var index uint64
	apply := func(op string, cmd registrar.Command) registrar.Result {
		index++
		return divergent.Apply(index, registrar.Proposal{Principal: "owner", Op: op, Command: cmd})
	}
	instance := func(g string) registrar.Command {
		return registrar.Command{Kind: registrar.KindInstance, Instance: "w", Key: "instance/w", Generation: g, IfRevision: divergent.Get("instance/w").Revision, Value: []byte(fmt.Sprintf(`{"id":"w","generation":%q}`, g))}
	}
	for i, g := range []string{"g", "k0", "k1", "k2", "k3", "k4", "k5", "k6", "k7", "k8"} {
		if got := apply(g, instance(g)); got.Err() != nil {
			t.Fatal(g, got)
		}
		if i == 0 {
			continue
		}
		hash, err := restored.snaps.put(divergent.Encode())
		if err != nil {
			t.Fatal(err)
		}
		restored.mu.Lock()
		err = restored.install(consensus.SnapshotRef{Epoch: epoch, Index: divergent.Applied, Term: 1, Members: members, Digest: hash})
		held, applied := restored.local.held, restored.m.Restrictions()
		restored.mu.Unlock()
		if err != nil || !held.Cells["w/g"].Overflow && !applied.Cells["w/g"].Overflow || !held.Restricted("w", "g", "", nil, nil) && !applied.Blocked("w", "g") {
			t.Fatal("ordinary end reclaimed sticky overflow", g, err)
		}
		if i != 1 {
			continue
		}
		// The rejoined Node proposes its held overflow, as its resend does.
		// The group applies it although it ended g ordinarily.
		c := held.Cells["w/g"]
		r := c.Origins["a"]
		value, err := json.Marshal(registrar.Delta{Record: &r, Evidence: c.Evidence})
		if err != nil {
			t.Fatal(err)
		}
		cmd := registrar.Command{Kind: registrar.KindRestrict, Instance: "w", Generation: "g", Key: "instance/w", Value: value}
		if got := apply("restrict/"+cmd.Digest(), cmd); got.Err() != nil || !divergent.Restrictions().Cells["w/g"].Overflow {
			t.Fatal("the group refused sticky overflow of an ended generation", got)
		}
	}
	if restored.m.Ended("w", "g") || divergent.Ended("w", "g") {
		t.Fatal("g is still in ordinary history")
	}
	if got := apply("revive", instance("g")); got.Code != registrar.CodeReserved {
		t.Fatal("the group revived an overflowed generation", got)
	}
}

type stalledProposals struct {
	consensus.Plugin
	count uint64
}

func (p *stalledProposals) Propose([]byte) (consensus.Proposed, error) {
	p.count++
	return consensus.Proposed{Index: p.count, Term: 1}, nil
}
func TestRestrictionFlightLimit(t *testing.T) {
	p := &stalledProposals{}
	n := Node{cons: p, readyTerm: 1, m: registrar.NewMachine(consensus.Epoch{N: 1, Node: nodeA})}
	for range 3 {
		for i := range 8 {
			n.proposeRestriction(fmt.Sprint(i), nil)
		}
	}
	if p.count != 4 {
		t.Fatal(p.count)
	}
	n.m.Skip(1)
	n.proposeRestriction("0", nil)
	if p.count != 5 {
		t.Fatal(p.count)
	}
}

type isolationTail struct {
	consensus.Plugin
	tailSource
}

func (s isolationTail) PinTail() (uint64, func(uint64, int) ([]consensus.Entry, uint64, error)) {
	return 1, func(from uint64, _ int) ([]consensus.Entry, uint64, error) {
		r := registrar.Restriction{Instance: "x", Generation: "g", Origin: "1", Effect: "isolate", Hi: 1}
		b, _ := json.Marshal(registrar.Delta{Record: &r})
		p := registrar.Proposal{Principal: "peer", Op: "late", Command: registrar.Command{Kind: registrar.KindRestrict, Instance: "x", Generation: "g", Key: "instance/x", Value: b}}
		return []consensus.Entry{{Index: from + 1, Term: 1, Data: p.Encode()}}, 0, nil
	}
}
func TestRecoveryDominatedIsolationTail(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cons = isolationTail{n.cons, n.cons.(tailSource)}
	n.local.held.Retired = map[string]bool{"x/g": true}
	p, err := n.capture(context.Background(), nodeA, newIncarnation(), "")
	if err != nil {
		t.Fatal(err)
	}
	h, err := registrar.DecodeRestrictions(p.held)
	if err != nil || len(h.Cells) != 0 || !h.Retired["x/g"] {
		t.Fatal(h, err)
	}
}

func TestRecoveryNullPolicy(t *testing.T) {
	w, _, _ := sealedGroup(t)
	n := w.nodes[nodeA]
	ctx := context.Background()
	if err := n.cfg.Store.Update(ctx, func(tx registrar.Tx) error { return tx.Put(registrar.Collection, "p00/0", []byte(`[null]`)) }); err != nil {
		t.Fatal(err)
	}
	n.Stop()
	if _, err := New(ctx, n.cfg); !errors.Is(err, registrar.ErrInvalid) {
		t.Fatal("accepted transition without policy", err)
	}
}

func TestRecoveryFullOverlaySnapshot(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.Load
	var h, applied registrar.Restrictions
	r := registrar.Restriction{Instance: "x", Generation: "g", Origin: "a", Effect: "revoke", Hi: 1}
	for i := range registrar.MaxRestrictions {
		r.Permission = fmt.Sprint(i)
		if h.Hold(r) != registrar.CodeOK {
			t.Fatal(i)
		}
	}
	purge := registrar.Restriction{Instance: "y", Generation: "g", Origin: "a", Effect: "purge", Hi: 1}
	if applied.Hold(purge) != registrar.CodeOK || n.m.FoldRestrictions(applied) != nil || n.persistHeld(h) != nil {
		t.Fatal("seed")
	}
	incoming := n.m.AppliedView()
	incoming.Skip(n.m.Applied + 1)
	if err := n.saveReplacement(incoming); err != nil {
		t.Fatal("covered purge", err)
	}
	fresh := registrar.NewMachine(n.m.Epoch)
	for i, g := range []string{"g", "next"} {
		cmd := registrar.Command{Kind: registrar.KindInstance, Instance: "x", Key: "instance/x", Generation: g, IfRevision: fresh.Get("instance/x").Revision, Value: []byte(fmt.Sprintf(`{"id":"x","generation":%q}`, g))}
		if got := fresh.Apply(uint64(i+1), registrar.Proposal{Principal: "owner", Op: g, Command: cmd}); got.Err() != nil {
			t.Fatal(got)
		}
	}
	if err := n.saveReplacement(fresh); err != nil || len(n.local.held.Rows) != 1 || n.local.held.Watermark(purge) != 1 {
		t.Fatal("ended rows did not free capacity", err)
	}
}

func TestRecoverySnapshotJoinPolicy(t *testing.T) {
	w := newNet(t, nodeA, nodeB)
	n := w.nodes[nodeB]
	n.cfg.LoadLocal = n.cfg.Store.Load
	n.cfg.Store = joinMachineStore{n.cfg.Store}
	m := registrar.NewMachine(consensus.Epoch{N: 1, Node: nodeA})
	epoch := consensus.Epoch{N: 2, Node: nodeA}
	if err := m.Recover(epoch, digest("plan")); err != nil {
		t.Fatal(err)
	}
	if err := n.Join(epoch, []consensus.Member{voter(nodeA), member(nodeB, consensus.Learner)}); err != nil {
		t.Fatal(err)
	}
	hash, err := n.snaps.put(m.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if err = n.install(consensus.SnapshotRef{Epoch: epoch, Term: 1, Index: m.Applied, Digest: hash, Members: n.join.Members}); err != nil {
		t.Fatal(err)
	}
	n.Stop()
	ctx := context.Background()
	restored, err := New(ctx, n.cfg)
	if err != nil || restored.repair.installed != nil || !restored.m.Recovering() {
		t.Fatal("snapshot-only recovery", err)
	}
	if err = n.cfg.Store.Update(ctx, func(tx registrar.Tx) error { return tx.Put(registrar.Collection, "p00/0", []byte(`[null]`)) }); err != nil {
		t.Fatal(err)
	}
	if _, err = New(ctx, n.cfg); !errors.Is(err, registrar.ErrInvalid) {
		t.Fatal("accepted null snapshot policy", err)
	}
}
