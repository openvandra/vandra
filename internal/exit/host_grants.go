package exit

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (h *Host) Offer(ctx context.Context, label string, entries []*apppb.ExitEntry, days int) (string, error) {
	if days < 1 || days > 366 {
		return "", errors.New("choose 1 to 366 days")
	}
	return h.OfferUntil(ctx, label, entries, time.Now().Add(time.Duration(days)*24*time.Hour))
}

// OfferUntil offers a grant ending at expires, or, zero, one that does
// not end until revoked.
func (h *Host) OfferUntil(ctx context.Context, label string, entries []*apppb.ExitEntry, expires time.Time) (string, error) {
	code, reason, err := h.offerUntil(ctx, label, entries, expires)
	if err != nil {
		// Only the Exit's log is told why; the error returned is unchanged.
		slog.Info("exit offer refused", "reason", reason)
	}
	return code, err
}

func (h *Host) offerUntil(ctx context.Context, label string, entries []*apppb.ExitEntry, expires time.Time) (string, string, error) {
	now := time.Now()
	if !keywire.ValidName(label) || strings.TrimSpace(label) == "" || !validEnd(expires, now) || len(entries) == 0 || len(entries) > MaxEntries {
		return "", "invalid", errors.New("choose a label, 1 to 32 entries and 1 to 366 days or no expiry")
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if !validEntry(e) || seen[e.Agent+":"+e.Provider] {
			return "", "invalid", errors.New("invalid or duplicate Exit entry")
		}
		seen[e.Agent+":"+e.Provider] = true
		if h.Server.Engines.Engine(e.Agent) == nil {
			return "", "no_engine", errors.New("agent cannot answer bridges")
		}
		if err := h.Use(ctx, e.Agent, e.Provider); err != nil {
			return "", "not_available", err
		}
		if e.Provider != "" {
			if _, err := h.Server.Providers.Resolve(ctx, e.Agent, e.Provider); err != nil {
				return "", "provider", err
			}
		}
	}
	offer, err := h.Reach()
	if err != nil {
		return "", "no_endpoint", err
	}
	if len(offer.Endpoints)+len(offer.Relays) == 0 {
		return "", "no_endpoint", errors.New("configure an endpoint, LAN serving or a relay before making an offer")
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "internal", err
	}
	var id [16]byte
	if _, err = rand.Read(id[:]); err != nil {
		return "", "internal", err
	}
	g := &apppb.ExitGrant{Id: id[:], Label: label, Entries: entries, ExpiresMs: endMs(expires), RedeemByMs: now.Add(15 * time.Minute).UnixMilli()}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tokens == nil {
		return "", "not_ready", errors.New("exit transport is not ready")
	}
	if h.name == "" {
		return "", "not_ready", errors.New("exit has no name yet")
	}
	token, err := h.tokens.SignInvite(id, public, []byte(GrantMarker), time.UnixMilli(g.RedeemByMs))
	if err != nil {
		return "", "internal", err
	}
	if len(h.records) >= MaxGrants {
		return "", "capacity", errors.New("too many Exit grants")
	}
	for _, r := range h.records {
		if r.Grant.Label == label {
			return "", "label_taken", errors.New("grant label already exists")
		}
	}
	key := hex.EncodeToString(id[:])
	h.records[key] = &hostGrant{Grant: g, InviteKey: public}
	if err = h.file.save(h.records); err != nil {
		delete(h.records, key)
		return "", "internal", err
	}
	// The label is the lender's note of whom it lent to; the borrower sees
	// the lending machine.
	offer.Name = h.name
	offer.Invite = token
	code, err := EncodeOffer(&apppb.AddExit{Offer: offer, InvitePrivate: private})
	return code, "internal", err
}

// GrantLabel is the label of the active grant peer holds, or empty when
// it holds none. Request history takes a snapshot without exposing the store.
func (h *Host) GrantLabel(peer keywire.Peer) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, err := h.check(peer, nil)
	if err != nil {
		return ""
	}
	return r.Grant.Label
}

// Grants are the Exit's grants, each with the cache its requests used in
// the last hour and day.
func (h *Host) Grants() []*apppb.ExitGrant {
	var cache map[string]grantCache
	if h.Server.Database != nil {
		var err error
		if cache, err = h.Server.Database.cacheByGrant(time.Now(), 4*MaxGrants); err != nil {
			slog.Error("reading Exit cache use failed")
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*apppb.ExitGrant, 0, len(h.records))
	for key, r := range h.records {
		g := proto.CloneOf(r.Grant)
		if c, ok := cache[key]; ok {
			g.CacheHour, g.CacheDay = c.hour, c.day
		}
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b *apppb.ExitGrant) int { return strings.Compare(a.Label, b.Label) })
	return out
}

// grantKey is the key of the grant named by its id in hex or its label.
func (h *Host) grantKey(label string) string {
	if _, ok := h.records[label]; ok {
		return label
	}
	for key, r := range h.records {
		if r.Grant.Label == label {
			return key
		}
	}
	return ""
}

// SetExpiry has the grant named by label (or id) end at expires, or,
// zero, not until revoked; its borrower renews its share without being
// invited again. A grant revoked or already ended stays so.
func (h *Host) SetExpiry(label string, expires time.Time) error {
	now := time.Now()
	if !validEnd(expires, now) {
		return errors.New("choose 1 to 366 days or no expiry")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	id := h.grantKey(label)
	if id == "" {
		return errors.New("no such Exit grant")
	}
	g := h.records[id].Grant
	if g.Revoked {
		return errors.New("the Exit grant is revoked")
	}
	if now.UnixMilli() >= g.ExpiresMs {
		return errors.New("the Exit grant has ended; offer a new one")
	}
	old := g.ExpiresMs
	g.ExpiresMs = endMs(expires)
	if err := h.file.save(h.records); err != nil {
		g.ExpiresMs = old
		return err
	}
	return nil
}

func (h *Host) Revoke(label string) error {
	h.mu.Lock()
	id := h.grantKey(label)
	if id == "" {
		h.mu.Unlock()
		return errors.New("no such Exit grant")
	}
	r := h.records[id]
	r.Grant.Revoked = true
	// End active turns before disk I/O; a failed save must not restore access.
	for turn := range h.turns[id] {
		turn.cancel()
	}
	saveErr := h.file.save(h.records)
	share := [16]byte(r.Grant.Id)
	tokens := h.tokens
	h.mu.Unlock()
	if tokens != nil {
		tokens.CloseGuests(share)
	}
	return saveErr
}
