package app

import (
	"context"
	"crypto/sha256"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) ViewRows(ctx context.Context, peer keywire.Peer, name string, after uint64, limit, maxBytes int) (state.Page, error) {
	_, g, rest, err := a.guestName(ctx, peer, name)
	if err != nil {
		return state.Page{}, err
	}
	var rows []state.Row
	switch rest {
	case "":
		view := &apppb.SharedSession{Title: g.GetTitle(), Sharer: g.GetSharer(), Level: g.GetLevel(), ExpiresMs: g.GetExpiresMs(), Reach: a.shareReach()}
		err = a.srv.Update(ctx, func(tx state.Tx) error {
			session, err := loadSession(tx, g.GetSession())
			if err != nil {
				return err
			}
			if g.GetLevel() == apppb.ShareLevel_SHARE_LEVEL_MANAGE {
				view.Session = guestSessionCopy(session)
			}
			if g.GetLevel() >= apppb.ShareLevel_SHARE_LEVEL_MESSAGE {
				if b, ok, err := tx.Get(agents, session.GetAgent()); err != nil {
					return err
				} else if ok {
					ag := &apppb.Agent{}
					if proto.Unmarshal(b, ag) == nil {
						view.Steer = ag.GetSteer()
					}
				} else if _, ok := as[Steerer](a.agent(session.GetAgent())); ok {
					view.Steer = true
				}
			}
			if g.GetScope().GetSnapshot() == "" {
				view.Running = session.GetState() != apppb.SessionState_SESSION_STATE_IDLE
				for _, t := range session.GetBackground() {
					view.BackgroundCalls = append(view.BackgroundCalls, t.GetCall())
				}
				if view.Running {
					if view.OwnTurn, err = guestOwnsTurn(tx, g.GetSession(), peer); err != nil {
						return err
					}
				}
			}
			queue, err := loadQueue(tx, g.GetSession())
			if err != nil {
				return err
			}
			view.Translation = guestTranslationSettings(queue.index.Translation)
			view.TranslationFailures = queue.translationFailures(&peer)
			entries, err := queue.entries()
			if err != nil {
				return err
			}
			// A failed steer has not reached the agent. Its author can
			// withdraw it just like a waiting queue entry.
			for _, m := range queue.index.Steering {
				if m.GetTranslation().GetFailed() && ownsGuest(m.Guest, peer) {
					entries = append(entries, m)
				}
			}
			for _, q := range entries {
				if g.GetLevel() == apppb.ShareLevel_SHARE_LEVEL_MANAGE || ownsGuest(q.GetGuest(), peer) {
					view.Queued = append(view.Queued, withoutToken(q))
				}
			}
			if g.GetLevel() == apppb.ShareLevel_SHARE_LEVEL_MANAGE || ownsGuest(queue.starting().GetGuest(), peer) {
				view.Starting = withoutToken(queue.starting())
			}
			list, err := ids(tx, reviews)
			if err != nil {
				return err
			}
			for _, id := range list {
				r, ok, err := loadReview(tx, id)
				if err != nil {
					return err
				}
				if ok && ownsGuest(r.GetGuest(), peer) {
					view.Waiting = append(view.Waiting, r.GetText())
				}
			}
			return nil
		})
		if err != nil {
			return state.Page{}, err
		}
		if g.GetScope().GetFrom() != "" {
			if _, _, err := a.fromOffset(ctx, g.GetSession(), g.GetScope().GetFrom()); err != nil {
				view.Running, view.BackgroundCalls = false, nil
			}
		}
		if g.GetLevel() == apppb.ShareLevel_SHARE_LEVEL_MANAGE {
			if err := a.manageView(ctx, view); err != nil {
				return state.Page{}, err
			}
		}
		view.Translations, err = a.guestDisplayCopies(ctx, g.GetSession())
		if err != nil {
			return state.Page{}, err
		}
		a.guestTranslations(ctx, peer, g, view)
		for _, at := range view.GetStarting().GetAttachments() {
			at.Blob = sharePrefix(peer) + at.GetBlob()
		}
		for _, q := range view.GetQueued() {
			for _, at := range q.GetAttachments() {
				at.Blob = sharePrefix(peer) + at.GetBlob()
			}
		}
		view.Translations = fitTranslations(view, view.Translations)
		b, err := proto.Marshal(view)
		if err != nil {
			return state.Page{}, err
		}
		if len(b) > state.DefaultLimits().MaxValue {
			return state.Page{}, busy()
		}
		rows = []state.Row{{ID: "session", Data: b}}
	case "turns":
		rows, err = a.guestTurns(ctx, g)
		if err != nil {
			return state.Page{}, err
		}
	case "requests":
		rows, err = a.guestRows(ctx, requests, func(e state.Row) bool {
			r := &apppb.Request{}
			return proto.Unmarshal(e.Data, r) == nil && canAnswer(g, r, peer)
		})
		if err != nil {
			return state.Page{}, err
		}
	default:
		return state.Page{}, forbidden()
	}
	// A virtual collection's content hash resets its cursor when filtering changes.
	h := sha256.New()
	for _, e := range rows {
		h.Write([]byte(e.ID))
		h.Write([]byte{0})
		h.Write(e.Data)
	}
	p := state.Page{Epoch: epoch16(h.Sum(nil)), Head: uint64(len(rows))}
	size := 0
	for i, e := range rows {
		e.Version = uint64(i + 1)
		if e.Version <= after {
			continue
		}
		if len(p.Rows) >= limit || len(p.Rows) > 0 && size+len(e.Data) > maxBytes {
			p.More = true
			break
		}
		p.Rows = append(p.Rows, e)
		size += len(e.Data)
	}
	return p, nil
}

func (a *App) guestRows(ctx context.Context, collection string, allow func(state.Row) bool) ([]state.Row, error) {
	var rows []state.Row
	size := 0
	for after := uint64(0); ; {
		p, err := a.srv.Read(ctx, collection, after, 256, 1<<20)
		if err != nil {
			return nil, err
		}
		for _, e := range p.Rows {
			after = e.Version
			if !e.Deleted && allow(e) {
				size += len(e.Data)
				if len(rows) >= 1024 || size > 4<<20 {
					return nil, busy()
				}
				rows = append(rows, e)
			}
		}
		if !p.More {
			return rows, nil
		}
	}
}
func (a *App) shareReach() *apppb.Reach {
	if a.ShareNetwork == nil {
		return nil
	}
	r := a.ShareNetwork.ShareReach()
	return &apppb.Reach{Network: r.Network[:], NodeKey: r.NodeKey[:], Endpoints: r.Endpoints, Relays: r.Relays}
}

// guestSessionCopy clones s for a MANAGE guest, replacing raw plugin error
// details in applied permissions with a fixed failure marker so internal
// diagnostics never leave the Node to a guest, and leaving out what the
// Node tells its own of the session.
func guestSessionCopy(s *apppb.Session) *apppb.Session {
	out := proto.CloneOf(s)
	if o := out.GetLastTurn(); o != nil {
		o.Note = nil
	}
	if a := out.GetApplied(); a != nil && a.GetError() != "" {
		a.Error = "failed"
	}
	return out
}

// withoutToken is q without the token its owner sent it with: a guest is
// not told the owner's tokens.
func withoutToken(q *apppb.QueuedMessage) *apppb.QueuedMessage {
	if q.GetViaToken() == nil && q.GetTranslation() == nil {
		return q
	}
	q = proto.CloneOf(q)
	q.ViaToken = nil
	if q.Translation != nil {
		q.Translation.Settings = guestTranslationSettings(q.Translation.Settings)
	}
	return q
}
