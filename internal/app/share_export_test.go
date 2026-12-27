package app

import (
	"bytes"
	"context"
	"errors"
	"strconv"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// ShareTest provides transaction entry points without opening transport sockets.
type ShareTest struct {
	App    *App
	Server *state.State
	Store  state.Store
}

func NewShareTest(agent Agent) ShareTest {
	store := memStore()
	a := New(Offered{ID: "fake", Agent: agent})
	srv := openState(a, store)
	reported(a)
	return ShareTest{App: a, Server: srv, Store: store}
}

// reported has a's agents say how they sign in, as a Node running asks
// them before their turns start.
func reported(a *App) {
	a.probeAccounts(context.Background())
	a.turns.Wait()
}

// Reopen opens another App over the same store, as a Node starting again.
func (h ShareTest) Reopen(agent Agent) *App {
	a := New(Offered{ID: "fake", Agent: agent})
	openState(a, h.Store)
	reported(a)
	return a
}
func (h ShareTest) Query(ctx context.Context, peer keywire.Peer, name string, m proto.Message) ([]byte, error) {
	b, err := proto.Marshal(m)
	if err != nil {
		return nil, err
	}
	if err := h.authorize(ctx, peer, name); err != nil {
		return nil, err
	}
	if name == filesQuery {
		return (filer{h.App}).Query(ctx, peer, b)
	}
	if name == changesQuery {
		return (changeLister{h.App}).Query(ctx, peer, b)
	}
	return (shareQuery{h.App, name}).Query(ctx, peer, b)
}
func (h ShareTest) Command(ctx context.Context, peer keywire.Peer, name string, m proto.Message) error {
	b, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	if err := h.authorize(ctx, peer, name); err != nil {
		return err
	}
	if isArchiveCommand(name) {
		err = h.App.archiveCommand(ctx, state.UnlockedCall{Name: name, Peer: peer, Payload: b})
	} else if name == "session.update" {
		err = h.App.updateCommandUnlocked(ctx, state.UnlockedCall{Name: name, Peer: peer, Payload: b})
	} else {
		err = h.Server.Update(ctx, func(tx state.Tx) error {
			c := state.Call{Tx: tx, Peer: peer, Payload: b}
			if peer.Role == keywire.RoleGuest {
				return h.App.guestCommand(name)(ctx, c)
			}
			return h.App.commands()[name](ctx, c)
		})
	}
	var rejection *state.Rejection
	if errors.As(err, &rejection) && peer.Role == keywire.RoleGuest {
		_ = h.App.RefuseGuest(ctx, peer, name, rejection.Code)
	}
	return err
}
func (h ShareTest) Put(ctx context.Context, collection, id string, m proto.Message) error {
	return h.Server.Update(ctx, func(tx state.Tx) error { return putMessage(tx, collection, id, m) })
}
func (h ShareTest) Get(ctx context.Context, collection, id string, m proto.Message) error {
	return h.Server.Update(ctx, func(tx state.Tx) error {
		b, _, err := tx.Get(collection, id)
		if err != nil {
			return err
		}
		return proto.Unmarshal(b, m)
	})
}

// OpenLink has session's agent offer a link, answering its prompt's id.
func (h ShareTest) OpenLink(ctx context.Context, session string) (string, error) {
	op, err := linkOp(session, "t1", "c1", "")
	if err != nil {
		return "", err
	}
	return h.App.openLink(ctx, session, op, &apppb.OpenLinkPrompt{Title: "Sign in", Url: "https://ci.example.com/login"})
}
func (h ShareTest) Step(ctx context.Context, id string) error { return h.App.step(ctx, id) }
func (h ShareTest) Wait()                                     { h.App.turns.Wait() }
func (h ShareTest) Expire(ctx context.Context, at int64) error {
	return h.App.expireShares(ctx, millisTime(at))
}
func (h ShareTest) Audit(ctx context.Context, e *apppb.AuditEvent) error {
	return h.Server.Update(ctx, func(tx state.Tx) error { return h.App.auditEvent(tx, e) })
}

func (h ShareTest) SeedAudit(ctx context.Context, events []*apppb.AuditEvent) error {
	// A transaction writes at most a few thousand rows, so seed the events
	// in batches, then save their ids once they are all in.
	const batch = 2000
	var list []string
	for start := 0; start < len(events); start += batch {
		end := min(start+batch, len(events))
		if err := h.Server.Update(ctx, func(tx state.Tx) error {
			for _, e := range events[start:end] {
				if err := putMessage(tx, audit, e.GetId(), e); err != nil {
					return err
				}
				list = append(list, e.GetId())
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return h.Server.Update(ctx, func(tx state.Tx) error {
		return saveIDs(tx, audit, list)
	})
}
func (h ShareTest) PutIndexed(ctx context.Context, collection, id string, m proto.Message) error {
	return h.Server.Update(ctx, func(tx state.Tx) error {
		list, err := ids(tx, collection)
		if err != nil {
			return err
		}
		if err := putMessage(tx, collection, id, m); err != nil {
			return err
		}
		return saveIDs(tx, collection, append(list, id))
	})
}
func (h ShareTest) DeviceAnswer(ctx context.Context, peer keywire.Peer, m *apppb.AnswerRequest) error {
	b, _ := proto.Marshal(m)
	return h.Server.Update(ctx, func(tx state.Tx) error {
		return h.App.answerDeviceRequest(ctx, state.Call{Peer: peer, Tx: tx, Payload: b})
	})
}

func (h ShareTest) NoAskingPermission() {
	h.replaceAgent(noAsking{h.App.agent("fake")})
}

// replaceAgent registers agent as fake's generation, its loops left out.
func (h ShareTest) replaceAgent(agent Agent) {
	o := h.App.gens.currentOf("fake").Offered
	o.Agent = agent
	h.App.gens.register(o, "")
	reported(h.App)
}

type noAsking struct{ Agent }

func (noAsking) Permissions() []*apppb.PermissionLevel {
	return []*apppb.PermissionLevel{{Id: "full", Risk: apppb.PermissionRisk_PERMISSION_RISK_FULL}}
}

func (h ShareTest) Viewed(ctx context.Context, peer keywire.Peer, name string) {
	h.App.guestSubscribed(ctx, peer, name)
}

func (h ShareTest) ConfigureAgent(agent Agent, models []*apppb.Model) {
	h.replaceAgent(agent)
	h.App.models["fake"] = models
}
func (h ShareTest) HoldAccepts() func() {
	for range cap(h.App.shareAccept) {
		h.App.shareAccept <- struct{}{}
	}
	return func() {
		for range cap(h.App.shareAccept) {
			<-h.App.shareAccept
		}
	}
}

// CloseGuestsAtOnce drops the notice guests get before their connections
// close on revocation or expiry, so tests see the close at once.
func (a *App) CloseGuestsAtOnce() { a.guestNotice = 0 }

// Queue reads a session's queue, in order, and its entry about to start.
func (h ShareTest) Queue(ctx context.Context, session string) (queued []*apppb.QueuedMessage, starting *apppb.QueuedMessage, err error) {
	err = h.Server.Update(ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, session)
		if err != nil {
			return err
		}
		if queued, err = q.entries(); err != nil {
			return err
		}
		starting = q.starting()
		return nil
	})
	return queued, starting, err
}

// Enqueue adds entries to a session's queue, naming each.
func (h ShareTest) Enqueue(ctx context.Context, session string, entries ...*apppb.QueuedMessage) error {
	return h.Server.Update(ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, session)
		for _, m := range entries {
			if err == nil {
				err = q.add(m, false, false, testQueueRoom)
			}
		}
		return err
	})
}

// ReadGuestEntities reads a guest's rows under name, as the state layer
// does for a subscribing guest.
func (h ShareTest) ReadGuestEntities(ctx context.Context, peer keywire.Peer, name string, after uint64, limit, maxBytes int) (state.Page, error) {
	return h.App.ViewRows(ctx, peer, name, after, limit, maxBytes)
}

// ReadGuestLog reads a guest's log under name.
func (h ShareTest) ReadGuestLog(ctx context.Context, peer keywire.Peer, name string, from uint64, limit, maxBytes int) (state.LogPage, error) {
	return h.App.ReadLog(ctx, peer, name, from, limit, maxBytes)
}

// ReadGuestBlob reads a guest's blob by name.
func (h ShareTest) ReadGuestBlob(ctx context.Context, peer keywire.Peer, name string) ([]byte, bool, error) {
	return guestBlobs{h.App}.ReadBlob(ctx, peer, name, nil)
}

// ReadGuestBlobFit reads a guest's blob by name, as a copy within side
// pixels.
func (h ShareTest) ReadGuestBlobFit(ctx context.Context, peer keywire.Peer, name string, side int) ([]byte, bool, error) {
	return guestBlobs{h.App}.ReadBlob(ctx, peer, name, []byte(strconv.Itoa(side)))
}

// GuestBlobSink authorizes a guest's write at name and returns the sink it
// may write through, as the state layer admits an upload.
func (h ShareTest) GuestBlobSink(ctx context.Context, peer keywire.Peer, name string) (wholeSink, error) {
	w := shareWrites{h.App}
	if _, err := w.MaxBlob(ctx, peer, name); err != nil {
		return nil, err
	}
	return w, nil
}

// FollowCommand serves channel "command.output" on ch, of task of session.
func (h ShareTest) FollowCommand(ctx context.Context, session, task string, ch state.Channel) error {
	b, err := proto.Marshal(&apppb.CommandOutputOpen{Session: session, Task: task})
	if err != nil {
		return err
	}
	return h.App.followCommand(ctx, keywire.Peer{}, b, ch)
}

// AbortWholeUpload writes data as an upload and aborts it once whole, as a
// client cut off before the Node answered leaves it.
func AbortWholeUpload(a *App, data []byte) error {
	digest, _, err := state.HashBlob(context.Background(), bytes.NewReader(data), uint64(len(data)), blobChunk)
	if err != nil {
		return err
	}
	up, err := a.up().begin(uint64(len(data)), digest)
	if err != nil {
		return err
	}
	for i := uint64(0); i*uint64(blobChunk) < uint64(len(data)); i++ {
		start := i * uint64(blobChunk)
		if err := up.WriteChunk(context.Background(), i, data[start:min(start+uint64(blobChunk), uint64(len(data)))]); err != nil {
			return err
		}
	}
	up.Abort(context.Background())
	return nil
}

// UploadsHeld is the disk room uploads under way hold, and how many.
func UploadsHeld(a *App) (uint64, int) {
	a.uploadUse.mu.Lock()
	defer a.uploadUse.mu.Unlock()
	return a.uploadUse.disk, len(a.uploadUse.writing)
}

// UploadChunk is the chunk size uploads are hashed in.
var UploadChunk = blobChunk

// PutLive starts session's live log anew with items, as a turn would.
func (h ShareTest) PutLive(session string, items ...*apppb.Item) {
	t := &turn{}
	for _, item := range items {
		h.App.liveLogs.put(session, t, item, "")
	}
}

// authorize asks the App, as keywire does, before name runs for peer, as
// the kind the catalogue declares it.
func (h ShareTest) authorize(ctx context.Context, peer keywire.Peer, name string) error {
	kind := state.KindQuery
	if m, ok := api.Node.Method(name); ok && m.Kind == apppb.MethodKind_METHOD_KIND_COMMAND {
		kind = state.KindCommand
	}
	if err := h.App.Authorize(ctx, state.AuthRequest{Peer: peer, Kind: kind, Name: name}); err != nil {
		return &state.Rejection{Code: "forbidden", Message: err.Error()}
	}
	return nil
}

// NoteChild records session child of this Node as started by parent, as
// a session's agent starting it does.
func (h ShareTest) NoteChild(ctx context.Context, parent string, child *apppb.Session) error {
	child.Parent = h.App.sessionURI(parent)
	h.App.children.note(child.Parent, child.Id)
	return h.Server.Update(ctx, func(tx state.Tx) error {
		if err := h.App.writeParent(tx, child.Id, child.Parent); err != nil {
			return err
		}
		return putMessage(tx, sessions, child.Id, child)
	})
}

func (h ShareTest) StopCommand(ctx context.Context, m *apppb.StopCommand) error {
	b, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	_, err = h.App.stopCommand(ctx, keywire.Peer{}, b)
	return err
}
