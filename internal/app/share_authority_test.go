package app_test

import (
	"bytes"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestShareInviteValidationAndDeviceBoundary(t *testing.T) {
	f := sharing(t)
	_, err := f.Query(f.ctx, member, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	must(t, err)
	for i, change := range []func(*apppb.CreateInvite){
		func(q *apppb.CreateInvite) { q.Session = "absent" },
		func(q *apppb.CreateInvite) { q.Level = 0 },
		func(q *apppb.CreateInvite) { q.InviteKey = nil },
		func(q *apppb.CreateInvite) { q.Scope = nil },
		func(q *apppb.CreateInvite) { q.Level = apppb.ShareLevel_SHARE_LEVEL_APPROVE },
		func(q *apppb.CreateInvite) {
			q.Level = apppb.ShareLevel_SHARE_LEVEL_APPROVE
			q.ExpiresMs = time.Now().Add(8 * 24 * time.Hour).UnixMilli()
		},
		func(q *apppb.CreateInvite) {
			q.Level = apppb.ShareLevel_SHARE_LEVEL_MESSAGE
			q.Scope = &apppb.CreateInvite_From{From: "u1"}
		},
		func(q *apppb.CreateInvite) { q.ExpiresMs = time.Now().Add(-time.Hour).UnixMilli() },
	} {
		q := whole(apppb.ShareLevel_SHARE_LEVEL_VIEW)
		change(q)
		_, err := f.Query(f.ctx, member, "share.invite", q)
		code := "invalid"
		if i == 0 {
			code = "not_found"
		}
		refused(t, code, err)
	}
	q := whole(apppb.ShareLevel_SHARE_LEVEL_APPROVE)
	q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
	_, err = f.Query(f.ctx, member, "share.invite", q)
	must(t, err)
	_, guest := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	for _, p := range []keywire.Peer{guest, {Role: keywire.RoleOwner, Node: keywire.NodeID{1}}, {}} {
		_, err := f.Query(f.ctx, p, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
		refused(t, "forbidden", err)
	}
	_, err = f.Query(f.ctx, keywire.Peer{Role: keywire.RoleOwner}, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	refused(t, "forbidden", err)
}

func TestShareRedemptionIsPermanentIdempotentAndDurable(t *testing.T) {
	f := sharing(t)
	c, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	q := keywire.AcceptRequest{Share: c.id, InviteKey: c.key, Grant: c.grant, Grantee: p.Grantee(), Device: p.Key}
	first, err := f.App.Accept(f.ctx, q)
	must(t, err)
	// A new authority over the same store must retain the spent invite and token.
	restarted := f.Reopen(f.agent)
	restarted.ShareTokens = f.tokens
	again, err := restarted.Accept(f.ctx, q)
	must(t, err)
	if !bytes.Equal(first, again) {
		t.Fatal("retry changed token")
	}
	q.Grantee = keywire.Grantee{ID: [32]byte{10}}
	_, err = restarted.Accept(f.ctx, q)
	refused(t, "refused", err)
	q.Grantee = p.Grantee()
	q.Grant = []byte("forged")
	_, err = f.App.Accept(f.ctx, q)
	refused(t, "refused", err)
	if _, _, ok := f.App.Admit(c.id, p.Grantee()); !ok {
		t.Fatal("active share refused")
	}
	_, err = f.Query(f.ctx, member, "share.revoke", &apppb.RevokeShare{Id: c.id[:]})
	must(t, err)
	if _, _, ok := f.App.Admit(c.id, p.Grantee()); ok {
		t.Fatal("revoked share admitted")
	}
	q.Grant = c.grant
	_, err = f.App.Accept(f.ctx, q)
	refused(t, "refused", err)
	if len(f.tokens.closed) != 1 || f.tokens.closed[0] != c.id {
		t.Fatal("guests not closed")
	}
	var refusedEvents int
	for _, e := range liveRows(f.rows(t, "audit")) {
		a := &apppb.AuditEvent{}
		must(t, proto.Unmarshal(e.Data, a))
		if a.GetKind() == apppb.AuditKind_AUDIT_KIND_INVITE_REFUSED {
			refusedEvents++
		}
	}
	if refusedEvents != 3 {
		t.Fatalf("refusal audit: %d", refusedEvents)
	}
}

func TestShareExpiryRefusesBothPendingAndActive(t *testing.T) {
	f := sharing(t)
	q := whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE)
	q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
	c, p := f.invite(t, q)
	must(t, f.Expire(f.ctx, time.Now().Add(2*time.Hour).UnixMilli()))
	if _, _, ok := f.App.Admit(c.id, p.Grantee()); ok {
		t.Fatal("expired share admitted")
	}
	_, err := f.App.Accept(f.ctx, keywire.AcceptRequest{Share: c.id, InviteKey: c.key, Grant: c.grant, Grantee: p.Grantee()})
	refused(t, "refused", err)
	_, err = f.Query(f.ctx, member, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	must(t, err)
	pending := f.tokens.invites[len(f.tokens.invites)-1]
	must(t, f.Expire(f.ctx, time.Now().Add(25*time.Hour).UnixMilli()))
	_, err = f.App.Accept(f.ctx, keywire.AcceptRequest{Share: pending.id, InviteKey: pending.key, Grant: pending.grant, Grantee: p.Grantee()})
	refused(t, "refused", err)
	if len(f.tokens.closed) != 2 {
		t.Fatal("expiry did not close guests")
	}
}

func TestSharedAddChecksSignatureNetworkAndNodeKey(t *testing.T) {
	f := sharing(t)
	q := &apppb.AddShared{Share: []byte("token"), Reach: &apppb.Reach{Network: bytes.Repeat([]byte{1}, 32), NodeKey: bytes.Repeat([]byte{2}, 32)}}
	grant, _ := proto.Marshal(&apppb.Grant{Session: sessionID, Level: apppb.ShareLevel_SHARE_LEVEL_VIEW, Scope: &apppb.ShareScope{Kind: &apppb.ShareScope_Whole{Whole: &apppb.Whole{}}}})
	f.tokens.verified = keywire.Token{Kind: keywire.TokenShare, Share: [16]byte{1}, NodeKey: keywire.Key(q.GetReach().GetNodeKey()), Grant: grant}
	_, err := f.Query(f.ctx, member, "share.join", q)
	must(t, err)
	f.tokens.verified.Grantee.Anonymous = true
	_, err = f.Query(f.ctx, member, "share.join", q)
	refused(t, "invalid", err)
	f.tokens.verified.Grantee = keywire.Grantee{ID: [32]byte{9}}
	_, err = f.Query(f.ctx, member, "share.join", q)
	refused(t, "invalid", err)
	f.tokens.verified.Grantee = keywire.Grantee{}
	f.tokens.verified.NodeKey = keywire.Key{3}
	_, err = f.Query(f.ctx, member, "share.join", q)
	refused(t, "invalid", err)
	f.tokens.verified.NodeKey = keywire.Key(q.GetReach().GetNodeKey())
	f.tokens.verifyErr = errors.New("bad signature")
	_, err = f.Query(f.ctx, member, "share.join", q)
	refused(t, "invalid", err)
	_, err = f.Query(f.ctx, member, "share.leave", &apppb.RemoveShared{Id: bytes.Repeat([]byte{0}, 16)})
	must(t, err)
}

func TestShareRedemptionRacesAcrossNetworks(t *testing.T) {
	f := sharing(t)
	_, err := f.Query(f.ctx, member, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	must(t, err)
	c := f.tokens.invites[0]
	var wg sync.WaitGroup
	type result struct {
		request keywire.AcceptRequest
		err     error
	}
	results := make(chan result, 2)
	for _, network := range []keywire.NetworkID{{8}, {9}} {
		wg.Go(func() {
			q := keywire.AcceptRequest{Share: c.id, InviteKey: c.key, Grant: c.grant, Grantee: keywire.Grantee{ID: [32]byte(network)}}
			_, err := f.App.Accept(f.ctx, q)
			results <- result{q, err}
		})
	}
	wg.Wait()
	close(results)
	var winners []keywire.AcceptRequest
	for result := range results {
		if result.err == nil {
			winners = append(winners, result.request)
		} else {
			refused(t, "refused", result.err)
		}
	}
	if len(winners) != 1 {
		t.Fatalf("%d Networks redeemed one invite", len(winners))
	}
	_, err = f.App.Accept(f.ctx, winners[0])
	must(t, err)
}

func TestShareRejectsForgedKeysRevokedInvitesAndForeignAdmission(t *testing.T) {
	f := sharing(t)
	_, err := f.Query(f.ctx, member, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	must(t, err)
	c := f.tokens.invites[0]
	q := keywire.AcceptRequest{Share: c.id, InviteKey: bytes.Repeat([]byte{4}, 32), Grant: c.grant, Grantee: keywire.Grantee{ID: [32]byte{9}}}
	_, err = f.App.Accept(f.ctx, q)
	refused(t, "refused", err)
	q.InviteKey = c.key
	_, err = f.App.Accept(f.ctx, q)
	must(t, err)
	if _, _, ok := f.App.Admit(c.id, keywire.Grantee{ID: [32]byte{8}}); ok {
		t.Fatal("another Network was admitted")
	}
	_, err = f.Query(f.ctx, member, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	must(t, err)
	pending := f.tokens.invites[1]
	_, err = f.Query(f.ctx, member, "share.revoke", &apppb.RevokeShare{Id: pending.id[:]})
	must(t, err)
	_, err = f.App.Accept(f.ctx, keywire.AcceptRequest{Share: pending.id, InviteKey: pending.key, Grant: pending.grant, Grantee: keywire.Grantee{ID: [32]byte{9}}})
	refused(t, "refused", err)
	found := false
	for _, e := range liveRows(f.rows(t, "audit")) {
		a := &apppb.AuditEvent{}
		must(t, proto.Unmarshal(e.Data, a))
		if a.GetKind() == apppb.AuditKind_AUDIT_KIND_SHARE_REVOKED {
			found = bytes.Equal(a.GetBy(), member.Key[:])
		}
	}
	if !found {
		t.Fatal("revoke lacks device attribution")
	}
}

func TestShareRevokeIsIdempotentForEndedAndUnknownShares(t *testing.T) {
	f := sharing(t)
	c, _ := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	_, err := f.Query(f.ctx, member, "share.revoke", &apppb.RevokeShare{Id: c.id[:]})
	must(t, err)
	var first apppb.Share
	must(t, f.Get(f.ctx, "shares", hex.EncodeToString(c.id[:]), &first))
	_, err = f.Query(f.ctx, member, "share.revoke", &apppb.RevokeShare{Id: c.id[:]})
	must(t, err)
	var again apppb.Share
	must(t, f.Get(f.ctx, "shares", hex.EncodeToString(c.id[:]), &again))
	if !proto.Equal(&first, &again) || len(f.tokens.closed) != 1 {
		t.Fatal("repeat revoke changed ended share")
	}
	q := whole(apppb.ShareLevel_SHARE_LEVEL_APPROVE)
	q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
	expired, _ := f.invite(t, q)
	must(t, f.Expire(f.ctx, time.Now().Add(2*time.Hour).UnixMilli()))
	must(t, f.Get(f.ctx, "shares", hex.EncodeToString(expired.id[:]), &first))
	_, err = f.Query(f.ctx, member, "share.revoke", &apppb.RevokeShare{Id: expired.id[:]})
	must(t, err)
	must(t, f.Get(f.ctx, "shares", hex.EncodeToString(expired.id[:]), &again))
	if !proto.Equal(&first, &again) {
		t.Fatal("revoke overwrote expired share")
	}
	_, err = f.Query(f.ctx, member, "share.revoke", &apppb.RevokeShare{Id: make([]byte, 16)})
	refused(t, "not_found", err)
}

func TestShareAcceptUsesTransportBusySentinel(t *testing.T) {
	f := sharing(t)
	release := f.HoldAccepts()
	defer release()
	_, err := f.App.Accept(f.ctx, keywire.AcceptRequest{})
	if !errors.Is(err, keywire.ErrBusy) {
		t.Fatalf("got %v, want keywire.ErrBusy", err)
	}
}

func TestShareAuthorityUsesRealTransportTokens(t *testing.T) {
	f := sharing(t)
	signer := keywire.NewSigner([32]byte{53})
	network := keywire.GenesisNetwork(signer.Public(), app.Domain)
	roster, err := keywire.OpenRoster(network, keywire.MemoryRosterStore(), time.Now, app.Domain)
	must(t, err)
	key, err := keywire.GenerateKeypair()
	must(t, err)
	must(t, roster.Grant(signer, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: signer.Public(), Noise: key.Public, Node: keywire.NodeID{54}, Name: "Synthetic Node"}))
	node, err := keywire.New(keywire.Config{Domain: app.Domain, App: "vandra", Network: network, Keypair: key, Signer: signer, Roster: roster, Guests: f.App, GuestRosters: nodekit.GuestRosterDir(t.TempDir()), Limits: keywire.DefaultLimits()})
	must(t, err)
	t.Cleanup(func() { _ = node.Close() })
	f.App.ShareTokens = node
	q := whole(apppb.ShareLevel_SHARE_LEVEL_VIEW)
	b, err := f.Query(f.ctx, member, "share.invite", q)
	must(t, err)
	var invitation apppb.ShareInvitation
	must(t, proto.Unmarshal(b, &invitation))
	invite := invitation.GetToken()
	verified, err := keywire.VerifyToken(invite, network, time.Now(), app.Domain)
	must(t, err)
	if verified.Kind != keywire.TokenInvite || verified.NodeKey != key.Public {
		t.Fatal("invalid transport invite")
	}
	share, err := f.App.Accept(f.ctx, keywire.AcceptRequest{Share: verified.Share, InviteKey: verified.InviteKey, Grant: verified.Grant, Grantee: keywire.Grantee{ID: [32]byte{55}}})
	must(t, err)
	token, err := keywire.VerifyToken(share, network, time.Now(), app.Domain)
	must(t, err)
	if token.Kind != keywire.TokenShare || token.Share != verified.Share || token.Grantee != (keywire.Grantee{ID: [32]byte{55}}) || !bytes.Equal(token.Grant, verified.Grant) {
		t.Fatal("transport token did not preserve grant")
	}
}
