package node

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"sync"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/nodekit"
)

// handoffTTL bounds how long a handoff invite stays usable.
const handoffTTL = 5 * time.Minute

// pairingHub decides every pairing: it holds the open invites and the
// handoffs among them, gates knocks, waits for a person on the ones that
// need one, and lets a knock that brings the Node password in without one.
type pairingHub struct {
	invites  nodekit.Invites
	gate     nodekit.KnockGate
	waiting  *pairings
	password *entry
	devs     *devices
	log      *slog.Logger
	// admitted flushes the published endpoints once a device is let in,
	// so a device paired through a relay learns how to dial back.
	admitted func()
	// announce tells the console a pairing is waiting for a person, with
	// the code to compare and how to allow it.
	announce func(keywire.Pairing)

	mu sync.Mutex
	// handoffs maps an open handoff invite to the handoff id a device
	// paired through it is recorded by.
	handoffs map[[16]byte]string
	// invite and handoff are the latest of each kind opened: a new one
	// replaces it, so that one link of each works at a time.
	invite, handoff [16]byte

	approve nodekit.Approve
}

// newPairingHub wires the hub and builds its Approve.
func newPairingHub(waiting *pairings, password *entry, devs *devices, log *slog.Logger, admitted func(), announce func(keywire.Pairing)) *pairingHub {
	h := &pairingHub{waiting: waiting, password: password, devs: devs, log: log, admitted: admitted, announce: announce, handoffs: map[[16]byte]string{}}
	wrapped := h.gate.Wrap(h.answered)
	h.approve = func(ctx context.Context, p keywire.Pairing) keywire.Approval {
		if p.Method == keywire.PairKnock {
			if p.Request.Kind != keywire.PairDevice && ctx.Value(trustedPairingRequest{}) != nil {
				return keywire.Approval{}
			}
			// A knock that brings the Node's password needs no person and no gate.
			if pw := decodePairData(p.Request.Data).Password; pw != "" {
				if !h.password.check(pw) {
					h.log.Info("knock with a wrong password", "key", p.Key.String())
					return keywire.Approval{}
				}
				h.log.Info("let in by password", "key", p.Key.String())
				h.admitted()
				return keywire.Approval{Allow: true, Meta: deviceMeta(p.Request)}
			}
		}
		// A handoff lets one device in without a person: the owner
		// authorized it when they made the handoff link, so it does not
		// wait and lands as a temporary member in the session.
		if p.Method == keywire.PairInvite {
			h.mu.Lock()
			hid, isHandoff := h.handoffs[p.Invite]
			h.mu.Unlock()
			if isHandoff {
				if !h.invites.Use(p.Invite) {
					return keywire.Approval{}
				}
				h.mu.Lock()
				delete(h.handoffs, p.Invite)
				h.mu.Unlock()
				h.admitted()
				h.devs.handedOff(p.Key, hid)
				h.log.Info("handoff used", "key", p.Key.String())
				return keywire.Approval{Allow: true, Temporary: true, Meta: deviceMeta(p.Request)}
			}
		}
		return wrapped(ctx, p)
	}
	return h
}

// answered waits for a person to allow the pairing, spends its invite, and
// records a handoff.
func (h *pairingHub) answered(ctx context.Context, p keywire.Pairing) keywire.Approval {
	if h.announce != nil {
		h.announce(p)
	}
	if !h.waiting.nk.Approve(ctx, p).Allow {
		return keywire.Approval{}
	}
	// An invite is spent only once allowed, so a denial does not burn it;
	// a race for the same invite loses here.
	if p.Method == keywire.PairInvite && !h.invites.Use(p.Invite) {
		return keywire.Approval{}
	}
	h.admitted()
	// Handoffs are let in without a person, before they reach here.
	return keywire.Approval{Allow: true, Meta: deviceMeta(p.Request)}
}

// open draws a fresh invite usable for ttl, in place of the one before.
func (h *pairingHub) open(ttl time.Duration) (keywire.Invite, time.Time, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.invites.Close(h.invite)
	inv, expires, err := h.invites.Open(ttl)
	if err == nil {
		h.invite = inv.ID
	}
	return inv, expires, err
}

// openHandoff draws an invite that lets one device in as a temporary
// member, returning the id the device is then recorded by.
func (h *pairingHub) openHandoff() (keywire.Invite, string, time.Time, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.invites.Close(h.handoff)
	delete(h.handoffs, h.handoff)
	inv, expires, err := h.invites.Open(handoffTTL)
	if err != nil {
		return keywire.Invite{}, "", time.Time{}, err
	}
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	id := hex.EncodeToString(raw)
	h.handoffs[inv.ID] = id
	h.handoff = inv.ID
	return inv, id, expires, nil
}

// list is a keywire.Config.Invites: the open invites.
func (h *pairingHub) list() []keywire.Invite { return h.invites.List() }
