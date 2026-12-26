package node

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// A device of Network S shares a session with Network G: a device of G
// redeems the invite and follows the session through S's Node as a guest,
// G's Node keeps the share for G, and revoking it ends the guest's access.
func TestShareAcrossNetworks(t *testing.T) {
	sDir, gDir := shortDir(t), shortDir(t)
	sDevice, sRecords := memberOf(t, sDir)
	gDevice, gRoster := memberOf(t, gDir)
	s, g := start(t, sDir), start(t, gDir)

	sNet := memberClient(t, s.network, sDevice, sRecords)
	if err := sNet.Connect(ctx(t), s.url, s.key); err != nil {
		t.Fatal(err)
	}
	sCl, err := state.NewClient(connOf(t, sNet), state.ClientOptions{RequestTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	session := "sessionaaaaaaaaaaaaaaaaaaa"
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	command(t, sCl, "session.create", msg(str(1, session), str(2, "Shared"), str(3, cwd), str(4, "fake")))
	command(t, sCl, "session.send", msg(str(1, session), str(2, "hello guest")))
	transcript := "transcript/" + session
	eventually(t, func() bool {
		b, err := tailLog(t, sCl, transcript, 100)
		return err == nil && containsEntry(b.Entries, "hello")
	})

	invitePub, invitePriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	invite, err := sCl.CommandResult(ctx(t), [16]byte{11}, "share.invite", msg(str(1, session), varint(2, 1), field(3, invitePub), field(5, nil)))
	if err != nil {
		t.Fatal(err)
	}
	invite = inviteToken(t, invite)

	guests := guestNetwork(t, g.network, gDevice, gRoster)
	redeem, err := guests.DialGuest(ctx(t), s.url, s.network, s.key, nil)
	if err != nil {
		t.Fatal(err)
	}
	share, err := redeem.AcceptInvite(ctx(t), invite, invitePriv, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = redeem.Close()
	token, err := keywire.VerifyToken(share, s.network, time.Now(), app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	id := hex.EncodeToString(token.Share[:])

	guest, err := guests.DialGuest(ctx(t), s.url, s.network, s.key, share)
	if err != nil {
		t.Fatal(err)
	}
	guestCl, err := state.NewClient(guest, state.ClientOptions{RequestTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := entities(t, guestCl, "share/"+id); err != nil || len(rows) != 1 {
		t.Fatalf("shared session rows %v, %v", rows, err)
	}
	updates, err := guestCl.SubscribeLog(ctx(t), "share/"+id+"/transcript", state.LogFrom{Tail: 100})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = updates.Close() }()
	if b, err := updates.Next(ctx(t)); err != nil || !containsEntry(b.Entries, "hello") {
		t.Fatalf("shared transcript %d entries, %v", len(b.Entries), err)
	}
	command(t, sCl, "session.send", msg(str(1, session), str(2, "live guest update")))
	for {
		b, err := updates.Next(ctx(t))
		if err != nil {
			t.Fatalf("following shared transcript: %v", err)
		}
		if containsEntry(b.Entries, "live guest update") {
			break
		}
	}
	var failure *state.Failure
	if _, err := entities(t, guestCl, "sessions"); !errors.As(err, &failure) || failure.Code != "forbidden" {
		t.Fatalf("guest read sessions: %v", err)
	}
	if _, err := tailLog(t, guestCl, transcript, 100); !errors.As(err, &failure) || failure.Code != "forbidden" {
		t.Fatalf("guest read the transcript outside its share: %v", err)
	}
	// Items being written reach a guest whole through its share, never
	// through the Node's own live log.
	if _, err := tailLog(t, sCl, "live-log/"+session, 100); err != nil {
		t.Fatalf("member read the live log: %v", err)
	}
	if _, err := tailLog(t, guestCl, "live-log/"+session, 100); !errors.As(err, &failure) || failure.Code != "forbidden" {
		t.Fatalf("guest read the live log: %v", err)
	}
	from := msg(str(1, session), varint(2, 1<<16))
	if _, err := sCl.Query(ctx(t), "transcript.from", from); err != nil {
		t.Fatalf("member asked where to open the transcript: %v", err)
	}
	if _, err := guestCl.Query(ctx(t), "transcript.from", from); !errors.As(err, &failure) || failure.Code != "forbidden" {
		t.Fatalf("guest asked where to open the transcript: %v", err)
	}
	back := msg(str(1, session), field(2, make([]byte, 16)), varint(3, 1), varint(4, 1<<16))
	if _, err := guestCl.Query(ctx(t), "transcript.back", back); !errors.As(err, &failure) || failure.Code != "forbidden" {
		t.Fatalf("guest asked where to read the transcript back from: %v", err)
	}
	// What the session's commands print is for the Node's own devices.
	out, err := guestCl.OpenChannel(ctx(t), "command.output", nil)
	if err == nil {
		_, err = out.Recv(ctx(t))
	}
	if !errors.As(err, &failure) || failure.Code != "forbidden" {
		t.Fatalf("guest followed a command: %v", err)
	}

	other := thirdNetwork(t)
	again, err := other.DialGuest(ctx(t), s.url, s.network, s.key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := again.AcceptInvite(ctx(t), invite, invitePriv, nil, nil); !errors.Is(err, keywire.ErrRefused) {
		t.Fatalf("second Network redeemed a spent invite: %v", err)
	}

	gNet := memberClient(t, g.network, gDevice, gRoster)
	if err := gNet.Connect(ctx(t), g.url, g.key); err != nil {
		t.Fatal(err)
	}
	gCl, err := state.NewClient(connOf(t, gNet), state.ClientOptions{RequestTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	reach := msg(field(1, s.network[:]), field(2, s.key[:]), str(3, s.url))
	if err := gCl.Command(ctx(t), [16]byte{12}, "share.join", msg(field(1, share), field(2, reach))); err != nil {
		t.Fatal(err)
	}
	if rows, err := entities(t, gCl, "shared"); err != nil || len(rows) != 1 || rows[0].id != id {
		t.Fatalf("shared rows %v, %v", rows, err)
	}

	if err := sCl.Command(ctx(t), [16]byte{13}, "share.revoke", msg(field(1, token.Share[:]))); err != nil {
		t.Fatal(err)
	}
	select {
	case <-guest.Done():
	case <-ctx(t).Done():
		t.Fatal("revoked guest still connected")
	}
	if _, err := guests.DialGuest(ctx(t), s.url, s.network, s.key, share); !errors.Is(err, keywire.ErrShareEnded) {
		t.Fatal("revoked share not refused as ended:", err)
	}

	want := map[uint64]bool{1: false, 2: false, 3: false, 4: false, 6: false, 9: false}
	eventually(t, func() bool {
		rows, err := entities(t, sCl, "audit")
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			kind := intField(r.data, 3)
			if _, ok := want[kind]; ok {
				want[kind] = true
			}
		}
		for _, seen := range want {
			if !seen {
				return false
			}
		}
		return true
	})
}

func TestShareWithAnonymousGuest(t *testing.T) {
	dir := shortDir(t)
	device, dRecords := memberOf(t, dir)
	s := start(t, dir)
	dNet := memberClient(t, s.network, device, dRecords)
	if err := dNet.Connect(ctx(t), s.url, s.key); err != nil {
		t.Fatal(err)
	}
	cl, err := state.NewClient(connOf(t, dNet), state.ClientOptions{RequestTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	session := "sessionaaaaaaaaaaaaaaaaaaa"
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	command(t, cl, "session.create", msg(str(1, session), str(2, "Shared"), str(3, cwd), str(4, "fake")))
	command(t, cl, "session.send", msg(str(1, session), str(2, "hello visitor")))
	eventually(t, func() bool {
		b, err := tailLog(t, cl, "transcript/"+session, 100)
		return err == nil && containsEntry(b.Entries, "hello")
	})
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	invite, err := cl.CommandResult(ctx(t), [16]byte{14}, "share.invite", msg(str(1, session), varint(2, 1), field(3, pub), field(5, nil)))
	if err != nil {
		t.Fatal(err)
	}
	invite = inviteToken(t, invite)
	static, err := keywire.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	redeem, err := keywire.DialAnonymous(ctx(t), appName, s.url, s.network, s.key, static, nil, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	share, err := redeem.AcceptInvite(ctx(t), invite, private, []byte("Visitor"), nil)
	_ = redeem.Close()
	if err != nil {
		t.Fatal(err)
	}
	token, err := keywire.VerifyToken(share, s.network, time.Now(), app.Domain)
	if err != nil || token.Grantee != (keywire.Grantee{ID: [32]byte(static.Public), Anonymous: true}) {
		t.Fatalf("token=%+v err=%v", token, err)
	}
	guest, err := keywire.DialAnonymous(ctx(t), appName, s.url, s.network, s.key, static, share, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guest.Close() })
	guestCl, err := state.NewClient(guest, state.ClientOptions{RequestTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	id := hex.EncodeToString(token.Share[:])
	if rows, err := entities(t, guestCl, "share/"+id); err != nil || len(rows) != 1 {
		t.Fatalf("shared session rows %v, %v", rows, err)
	}
	if b, err := tailLog(t, guestCl, "share/"+id+"/transcript", 100); err != nil || !containsEntry(b.Entries, "hello") {
		t.Fatalf("shared transcript %d entries, %v", len(b.Entries), err)
	}
	if err := cl.Command(ctx(t), [16]byte{15}, "share.revoke", msg(field(1, token.Share[:]))); err != nil {
		t.Fatal(err)
	}
	select {
	case <-guest.Done():
	case <-ctx(t).Done():
		t.Fatal("revoked anonymous guest still connected")
	}
	if c, err := keywire.DialAnonymous(ctx(t), appName, s.url, s.network, s.key, static, share, app.Domain); !errors.Is(err, keywire.ErrShareEnded) {
		if c != nil {
			_ = c.Close()
		}
		t.Fatal("revoked anonymous share not refused as ended:", err)
	}
}

// memberOf makes a member device of the Network of the Node in dir, before
// it starts, and returns its keys and the roster that names it.
func memberOf(t *testing.T, dir string) (keywire.Keypair, [][]byte) {
	t.Helper()
	id, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	kp, err := keywire.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	if err := id.Roster.Grant(id.Signer, keywire.Grant{Kind: keywire.GrantMember, Noise: kp.Public, Name: "Device", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return kp, id.Roster.Records()
}

func guestNetwork(t *testing.T, network keywire.NetworkID, kp keywire.Keypair, records [][]byte) *keywire.Network {
	t.Helper()
	store := keywire.MemoryRosterStore()
	if err := store.Save(records); err != nil {
		t.Fatal(err)
	}
	roster, err := keywire.OpenRoster(network, store, time.Now, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	n, err := keywire.New(keywire.Config{Domain: app.Domain, App: appName, Network: network, Keypair: kp, Roster: roster, Limits: keywire.DefaultLimits()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

// thirdNetwork is a member device of another Network, whose Node never runs.
func thirdNetwork(t *testing.T) *keywire.Network {
	t.Helper()
	dir := shortDir(t)
	kp, records := memberOf(t, dir)
	id, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	return guestNetwork(t, id.Network, kp, records)
}

func command(t *testing.T, cl *state.Client, name string, payload []byte) {
	t.Helper()
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		t.Fatal(err)
	}
	if err := cl.Command(ctx(t), id, name, payload); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func containsEntry(entries [][]byte, text string) bool {
	for _, e := range entries {
		if bytes.Contains(e, []byte(text)) {
			return true
		}
	}
	return false
}

func msg(fields ...[]byte) []byte { return bytes.Join(fields, nil) }

func field(n protowire.Number, b []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, n, protowire.BytesType), b)
}

func str(n protowire.Number, s string) []byte { return field(n, []byte(s)) }

func varint(n protowire.Number, v uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(nil, n, protowire.VarintType), v)
}

// fields returns the fields of a message by number, length-delimited ones
// as their bytes and varints encoded back as varints.
func fields(b []byte) map[protowire.Number][][]byte {
	out := map[protowire.Number][][]byte{}
	for len(b) > 0 {
		n, typ, l := protowire.ConsumeTag(b)
		if l < 0 {
			return out
		}
		b = b[l:]
		switch typ {
		case protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return out
			}
			out[n], b = append(out[n], v), b[m:]
		case protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return out
			}
			out[n], b = append(out[n], protowire.AppendVarint(nil, v)), b[m:]
		default:
			m := protowire.ConsumeFieldValue(n, typ, b)
			if m < 0 {
				return out
			}
			b = b[m:]
		}
	}
	return out
}

func intField(b []byte, n protowire.Number) uint64 {
	f := fields(b)[n]
	if len(f) == 0 {
		return 0
	}
	v, _ := protowire.ConsumeVarint(f[0])
	return v
}

type row struct {
	id   string
	data []byte
}

// entities subscribes to collection through cl and returns its live rows
// once the subscription has caught up.
func entities(t *testing.T, cl *state.Client, collection string) ([]row, error) {
	t.Helper()
	sub, err := cl.Subscribe(ctx(t), collection, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sub.Close() }()
	live := map[string][]byte{}
	for {
		b, err := sub.Next(ctx(t))
		if err != nil {
			return nil, err
		}
		if b.Reset {
			live = map[string][]byte{}
		}
		for _, r := range b.Rows {
			if r.Deleted {
				delete(live, r.ID)
			} else {
				live[r.ID] = r.Data
			}
		}
		if b.Synced {
			var rows []row
			for id, data := range live {
				rows = append(rows, row{id, data})
			}
			return rows, nil
		}
	}
}

// tailLog reads up to the last n entries of log through cl.
func tailLog(t *testing.T, cl *state.Client, log string, n uint64) (state.LogBatch, error) {
	t.Helper()
	sub, err := cl.SubscribeLog(ctx(t), log, state.LogFrom{Tail: n})
	if err != nil {
		return state.LogBatch{}, err
	}
	defer func() { _ = sub.Close() }()
	return sub.Next(ctx(t))
}

// inviteToken is the token of the ShareInvitation "share.invite" answered.
func inviteToken(t *testing.T, b []byte) []byte {
	t.Helper()
	var inv apppb.ShareInvitation
	if err := proto.Unmarshal(b, &inv); err != nil {
		t.Fatal(err)
	}
	return inv.GetToken()
}
