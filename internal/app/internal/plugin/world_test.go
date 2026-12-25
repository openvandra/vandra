package plugin

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// node is a local registrar whose freshness a test sets, and which can
// run a step of the test right after a read, as if the reader paused
// there.
type node struct {
	*registrar.Local
	fresh, stamped bool
	age            time.Duration
	// fail, if set, is every commit's answer.
	fail error

	mu         sync.Mutex
	pausedKey  string
	whilePause func()
}

// pauseAfter runs then once, right after the next read of key (a Get,
// or a List of that prefix) and before the reader goes on.
func (n *node) pauseAfter(key string, then func()) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.pausedKey, n.whilePause = key, then
}

func (n *node) Get(ctx context.Context, key string) (registrar.Entry, error) {
	e, err := n.Local.Get(ctx, key)
	n.paused(key)
	return e, err
}

func (n *node) List(ctx context.Context, prefix string) ([]registrar.Entry, error) {
	es, err := n.Local.List(ctx, prefix)
	n.paused(prefix)
	return es, err
}

// paused runs the step set to follow a read of key, if any.
func (n *node) paused(key string) {
	n.mu.Lock()
	then := n.whilePause
	if key != n.pausedKey {
		then = nil
	}
	if then != nil {
		n.whilePause = nil
	}
	n.mu.Unlock()
	if then != nil {
		then()
	}
}

func (n *node) Commit(ctx context.Context, c registrar.Command) (registrar.Revision, error) {
	if n.fail != nil {
		return registrar.Revision{}, n.fail
	}
	return n.Local.Commit(ctx, c)
}

func (n *node) Fresh() bool                     { return n.fresh }
func (n *node) StampAge() (time.Duration, bool) { return n.age, n.stamped }

type world struct {
	t      *testing.T
	ctx    context.Context
	reg    *node
	grants *Grants
	now    time.Time
	gen    Generation
	// Devices of the Network, by role.
	cli, app, phone, temporary, lapsed Device
}

const inst = "approver"

func newWorld(t *testing.T) *world {
	w := &world{t: t, ctx: context.Background(), reg: &node{Local: registrar.NewLocal(), fresh: true, stamped: true},
		now: time.Unix(1_800_000_000, 0), gen: NewGeneration()}
	w.grants = &Grants{Registrar: w.reg, Node: "n1", Now: func() time.Time { return w.now }}
	w.install(w.gen, "api.read", "autonomous", "calls.retry", "commands.to_agent", "approvals.fail_open", "approvals.allow_stale", "content.write")
	w.cli = Device{Key: "c1", Member: true}
	w.app = Device{Key: "a1", Member: true}
	w.phone = Device{Key: "d1", Member: true}
	w.temporary = Device{Key: "e1", Member: true, Temporary: true}
	w.lapsed = Device{Key: "f1"}
	return w
}

// install makes gen the instance's active generation, its manifest
// asking for reqs: a name, or a Request.
func (w *world) install(gen Generation, reqs ...any) { w.installAs(inst, gen, reqs...) }

func (w *world) installAs(id string, gen Generation, reqs ...any) {
	in := Instance{ID: id, Generation: gen}
	for _, r := range reqs {
		switch r := r.(type) {
		case string:
			in.Permissions = append(in.Permissions, Request{Name: r})
		case Request:
			in.Permissions = append(in.Permissions, r)
		}
	}
	w.commitInstance(in)
}

func (w *world) commitInstance(in Instance) {
	w.t.Helper()
	gen := in.Generation.String()
	if in.Removed {
		gen = ""
	}
	e, _ := w.reg.Get(w.ctx, instancePrefix+in.ID)
	b, _ := json.Marshal(in)
	if _, err := w.reg.Commit(w.ctx, registrar.Command{Kind: registrar.KindInstance, Key: instancePrefix + in.ID, IfRevision: e.Revision, Value: b,
		Instance: in.ID, Generation: gen}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) input(perm string) GrantInput {
	in := GrantInput{Instance: inst, Generation: w.gen, Permission: perm, Scope: Network, Typed: inst}
	if p := permissions[perm]; p.MaxAge {
		in.MaxAge = time.Hour
	}
	return in
}

func dev(d Device) Caller { return Caller{Device: &d} }

// propose asks for a critical grant as by and answers its proposal.
func (w *world) propose(in GrantInput, by Caller) string {
	w.t.Helper()
	id, recs, err := w.grants.Grant(w.ctx, in, by)
	if err != nil || id == "" || recs[0].Kind != RecordProposed {
		w.t.Fatalf("propose: %q %v %v", id, recs, err)
	}
	return id
}

// grant grants perm, confirming it if critical.
func (w *world) grant(in GrantInput) error {
	w.t.Helper()
	id, _, err := w.grants.Grant(w.ctx, in, dev(w.cli))
	if err != nil || id == "" {
		return err
	}
	_, err = w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst, Permanent: in.Permanent}, w.cli)
	return err
}

func (w *world) use(perm string) error {
	_, err := w.grants.Use(w.ctx, inst, w.gen, perm, Target{Node: "n1"})
	return err
}
