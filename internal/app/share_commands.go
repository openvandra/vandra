package app

import (
	"context"
	"encoding/hex"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) guestCommand(name string) state.CommandHandler {
	return func(ctx context.Context, c state.Call) error {
		envelope := &apppb.ShareCommand{}
		if proto.Unmarshal(c.Payload, envelope) != nil {
			return invalid("malformed share command")
		}
		s, g, err := a.guestGrant(c.Tx, c.Peer, envelope.GetShare())
		if err != nil {
			return err
		}
		if g.GetLevel() < apppb.ShareLevel_SHARE_LEVEL_MESSAGE {
			return forbidden()
		}
		guest := guestIdentity(s, c.Peer)
		if manageName(name) {
			inner := c
			inner.Payload = envelope.GetCommand()
			if err := a.manageCommand(ctx, inner, name, g, guest); err != nil {
				return err
			}
			return a.auditEvent(c.Tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_GUEST_CHANGED, Share: s.GetId(), Session: s.GetSession(), Guest: guest, Reason: name})
		}
		kind := apppb.AuditKind_AUDIT_KIND_GUEST_SENT
		switch name {
		case "share.send":
			m := &apppb.SendMessage{}
			if proto.Unmarshal(envelope.GetCommand(), m) != nil {
				return invalid("malformed send")
			}
			m.SessionId = g.GetSession()
			at, err := a.guestAttachments(c.Tx, c.Peer, m.GetText(), m.GetAttachments())
			if err != nil {
				return err
			}
			m.Attachments = at
			if len(m.GetText()) > maxPrompt || m.GetText() == "" && len(at) == 0 {
				return invalid("invalid message")
			}
			if m.GetSteer() && g.GetLevel() < apppb.ShareLevel_SHARE_LEVEL_APPROVE {
				session, err := loadSession(c.Tx, g.GetSession())
				if err != nil {
					return err
				}
				if session.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
					own, err := guestOwnsTurn(c.Tx, g.GetSession(), c.Peer)
					if err != nil {
						return err
					}
					if !own {
						return forbidden()
					}
				}
			}
			if g.GetReview() {
				list, err := ids(c.Tx, reviews)
				if err != nil {
					return err
				}
				if len(list) >= maxReviews {
					return busy()
				}
				review := &apppb.Review{Id: newRequestID(), Session: g.GetSession(), Guest: guest, Text: m.GetText(), Attachments: at, AtMs: time.Now().UnixMilli()}
				size := proto.Size(review)
				for _, id := range list {
					old, _, err := loadReview(c.Tx, id)
					if err != nil {
						return err
					}
					size += proto.Size(old)
				}
				if size > maxReviewBytes {
					return busy()
				}
				if err := putMessage(c.Tx, reviews, review.GetId(), review); err != nil {
					return err
				}
				if err := saveIDs(c.Tx, reviews, append(list, review.GetId())); err != nil {
					return err
				}
			} else if err := a.sendGuest(c.Tx, m, guest); err != nil {
				return err
			}
		case "share.unqueue", "share.editQueued":
			session, err := loadSession(c.Tx, g.GetSession())
			if err != nil {
				return err
			}
			var id int64
			unqueue, edit := &apppb.Unqueue{}, &apppb.EditQueued{}
			if name == "share.unqueue" {
				if proto.Unmarshal(envelope.GetCommand(), unqueue) != nil {
					return invalid("malformed unqueue")
				}
				id = unqueue.GetId()
				unqueue.SessionId = g.GetSession()
			} else {
				if proto.Unmarshal(envelope.GetCommand(), edit) != nil {
					return invalid("malformed edit")
				}
				id = edit.GetId()
				edit.SessionId = g.GetSession()
			}
			queue, err := loadQueue(c.Tx, session.GetId())
			if err != nil {
				return err
			}
			q, err := queue.queued(id)
			if err != nil {
				return err
			}
			if q == nil || g.GetLevel() != apppb.ShareLevel_SHARE_LEVEL_MANAGE && !ownsGuest(q.GetGuest(), c.Peer) {
				return forbidden()
			}
			// Sent now into a running turn, as steering it.
			if name == "share.unqueue" && unqueue.GetRun() && session.GetState() != apppb.SessionState_SESSION_STATE_IDLE && g.GetLevel() < apppb.ShareLevel_SHARE_LEVEL_APPROVE {
				own, err := guestOwnsTurn(c.Tx, g.GetSession(), c.Peer)
				if err != nil {
					return err
				}
				if !own {
					return forbidden()
				}
			}
			if name == "share.unqueue" {
				err = a.unqueue(c.Tx, unqueue)
			} else {
				err = a.editQueued(c.Tx, edit)
			}
			if err != nil {
				return err
			}
		case "share.cancel":
			m := &apppb.CancelTurn{}
			if proto.Unmarshal(envelope.GetCommand(), m) != nil {
				return invalid("malformed cancel")
			}
			m.SessionId = g.GetSession()
			if g.GetLevel() < apppb.ShareLevel_SHARE_LEVEL_APPROVE {
				own, err := guestOwnsTurn(c.Tx, g.GetSession(), c.Peer)
				if err != nil {
					return err
				}
				if !own {
					return forbidden()
				}
			}
			if err := a.cancel(c.Tx, m); err != nil {
				return err
			}
			kind = apppb.AuditKind_AUDIT_KIND_GUEST_STOPPED
		case "request.answer":
			m := &apppb.AnswerRequest{}
			if proto.Unmarshal(envelope.GetCommand(), m) != nil {
				return invalid("malformed answer")
			}
			r, ok, err := loadRequest(c.Tx, m.GetRequestId())
			if err != nil {
				return err
			}
			if !ok || !canAnswer(g, r, c.Peer) {
				return forbidden()
			}
			if err := a.answer(c.Tx, m); err != nil {
				return err
			}
			kind = apppb.AuditKind_AUDIT_KIND_GUEST_ANSWERED
		default:
			return forbidden()
		}
		reason := ""
		if g.GetLevel() == apppb.ShareLevel_SHARE_LEVEL_MANAGE && (name == "share.editQueued" || name == "share.unqueue") {
			kind = apppb.AuditKind_AUDIT_KIND_GUEST_CHANGED
			reason = name
		}
		return a.auditEvent(c.Tx, &apppb.AuditEvent{Kind: kind, Share: s.GetId(), Session: s.GetSession(), Guest: guest, Reason: reason})
	}
}

func (a *App) sendGuest(tx state.Tx, m *apppb.SendMessage, guest *apppb.Guest) error {
	before, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	agent := a.agent(before.GetAgent())
	if agent == nil {
		return &state.Rejection{Code: "unavailable", Message: "the agent is unavailable"}
	}
	managed, err := a.guestManaged(tx, guest)
	if err != nil {
		return err
	}
	if !managed {
		if _, err := guestPermission(agent, before.GetPermission()); err != nil {
			return err
		}
	}
	return a.sendAs(tx, m, guest, hex.EncodeToString(guest.GetDevice()))
}

func guestOwnsTurn(tx state.Tx, session string, peer keywire.Peer) (bool, error) {
	s, err := loadSession(tx, session)
	if err != nil {
		return false, err
	}
	q, err := loadQueue(tx, session)
	if err != nil {
		return false, err
	}
	if starting := q.starting(); starting != nil {
		return ownsGuest(starting.GetGuest(), peer), nil
	}
	r, ok, err := loadTurn(tx, session, turnID(s.GetTurns()))
	return ok && ownsGuest(r.GetGuest(), peer), err
}
