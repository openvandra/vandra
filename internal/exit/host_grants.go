package exit

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (h *Host) Offer(ctx context.Context, label string, entries []*apppb.ExitEntry, days int) (string, error) {
	if !keywire.ValidName(label) || strings.TrimSpace(label) == "" || days < 1 || days > 366 || len(entries) == 0 || len(entries) > MaxEntries {
		return "", errors.New("choose a label, 1 to 32 entries and 1 to 366 days")
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if !validEntry(e) || seen[e.Agent+":"+e.Provider] {
			return "", errors.New("invalid or duplicate Exit entry")
		}
		seen[e.Agent+":"+e.Provider] = true
		if h.Server.Engines.Engine(e.Agent) == nil {
			return "", errors.New("agent cannot answer bridges")
		}
		if err := h.Use(ctx, e.Agent, e.Provider); err != nil {
			return "", err
		}
		if e.Provider != "" {
			if _, err := h.Server.Providers.Resolve(ctx, e.Agent, e.Provider); err != nil {
				return "", err
			}
		}
	}
	offer, err := h.Reach()
	if err != nil {
		return "", err
	}
	if len(offer.Endpoints)+len(offer.Relays) == 0 {
		return "", errors.New("configure an endpoint, LAN serving or a relay before making an offer")
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	var id [16]byte
	if _, err = rand.Read(id[:]); err != nil {
		return "", err
	}
	now := time.Now()
	g := &apppb.ExitGrant{Id: id[:], Label: label, Entries: entries, ExpiresMs: now.Add(time.Duration(days) * 24 * time.Hour).UnixMilli(), RedeemByMs: now.Add(15 * time.Minute).UnixMilli()}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tokens == nil {
		return "", errors.New("exit transport is not ready")
	}
	token, err := h.tokens.SignInvite(id, public, []byte(GrantMarker), time.UnixMilli(g.RedeemByMs))
	if err != nil {
		return "", err
	}
	if len(h.records) >= MaxGrants {
		return "", errors.New("too many Exit grants")
	}
	for _, r := range h.records {
		if r.Grant.Label == label {
			return "", errors.New("grant label already exists")
		}
	}
	key := hex.EncodeToString(id[:])
	h.records[key] = &hostGrant{Grant: g, InviteKey: public}
	if err = h.file.save(h.records); err != nil {
		delete(h.records, key)
		return "", err
	}
	offer.Invite = token
	b, err := proto.Marshal(&apppb.AddExit{Offer: offer, InvitePrivate: private})
	return "vandra-exit:" + base64.RawURLEncoding.EncodeToString(b), err
}

func (h *Host) Grants() []*apppb.ExitGrant {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*apppb.ExitGrant, 0, len(h.records))
	for _, r := range h.records {
		out = append(out, proto.CloneOf(r.Grant))
	}
	slices.SortFunc(out, func(a, b *apppb.ExitGrant) int { return strings.Compare(a.Label, b.Label) })
	return out
}
func (h *Host) Revoke(label string) error {
	h.mu.Lock()
	var id string
	if _, ok := h.records[label]; ok {
		id = label
	} else {
		for key, r := range h.records {
			if r.Grant.Label == label {
				id = key
				break
			}
		}
	}
	if id == "" {
		h.mu.Unlock()
		return errors.New("no such Exit grant")
	}
	r := h.records[id]
	before := r.Grant.Revoked
	r.Grant.Revoked = true
	if err := h.file.save(h.records); err != nil {
		r.Grant.Revoked = before
		h.mu.Unlock()
		return err
	}
	for turn := range h.turns[id] {
		turn.cancel()
	}
	share := [16]byte(r.Grant.Id)
	tokens := h.tokens
	h.mu.Unlock()
	if tokens != nil {
		tokens.CloseGuests(share)
	}
	return nil
}
