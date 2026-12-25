package node

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

func TestJoinNode(t *testing.T) {
	for _, web := range []bool{false, true} {
		t.Run(map[bool]string{false: "cli", true: "web"}[web], func(t *testing.T) {
			published := &publications{}
			dir := shortDir(t)
			original, err := loadIdentity(dir)
			if err != nil {
				t.Fatal(err)
			}
			member := keywire.Key{9}
			if err := original.Roster.Grant(original.Signer, keywire.Grant{Kind: keywire.GrantMember, Noise: member, Name: "Tablet", Expires: time.Now().Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
			n := startWith(t, dir, Config{hooks: published.hooks()})
			joinedDir := shortDir(t)
			discarded := ""
			if web {
				old, err := loadIdentity(joinedDir)
				if err != nil {
					t.Fatal(err)
				}
				if err := old.Roster.Grant(old.Signer, keywire.Grant{Kind: keywire.GrantMember, Noise: keywire.Key{8}, Name: "Old tablet", Expires: time.Now().Add(time.Hour)}); err != nil {
					t.Fatal(err)
				}
				discarded = fmt.Sprintf("Discarding network %.12s: 1 devices, 1 owners.\n", hex.EncodeToString(old.Network[:]))
			}
			out := &syncBuffer{}
			result := make(chan error, 1)
			joinCtx := ctx(t)
			link := inviteOf(n).String()
			go func() {
				result <- Join(joinCtx, JoinConfig{Dir: joinedDir, Name: "Joined Node", Force: web, Out: out}, link)
			}()
			var code string
			eventually(t, func() bool {
				for _, line := range strings.Split(out.String(), "\n") {
					if strings.HasPrefix(line, "Code: ") {
						code = strings.TrimSuffix(strings.Fields(line)[1], ".")
						return true
					}
				}
				select {
				case err := <-result:
					t.Fatalf("join before code: %v", err)
				default:
				}
				return false
			})
			want := discarded + fmt.Sprintf("Code: %s. Allow it in Vandra or with `vandra pair allow %s` on the other Node.\n", code, code)
			if out.String() != want {
				t.Fatalf("instructions: %q", out.String())
			}
			eventually(t, func() bool { return len(published.pending()) == 1 })
			if pending := published.pending()[0]; pending.Kind != keywire.PairNode || pending.Name != "Joined Node" {
				t.Fatalf("pairing: %+v", pending)
			}
			if web {
				if !published.manager.AnswerPairing(published.pending()[0].ID, true) {
					t.Fatal("answer failed")
				}
			} else {
				answerCode(t, n.dir, code, true)
			}
			select {
			case err := <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx(t).Done():
				t.Fatal("join did not finish")
			}
			if out.String() != want+"Joined. Start it with `vandra node`.\n" {
				t.Fatalf("output: %q", out.String())
			}
			joined, err := loadIdentity(joinedDir)
			if err != nil {
				t.Fatal(err)
			}
			if joined.Network != n.network || joined.Network == keywire.GenesisNetwork(joined.Signer.Public(), app.Domain) || joined.Keypair.Public == n.key {
				t.Fatal("join did not create fresh keys on the invited network")
			}
			if !identityOwner(joined) || len(joined.Roster.Members()) != 1 || len(joined.Roster.Records()) != 6 {
				t.Fatalf("incomplete roster: %d records", len(joined.Roster.Records()))
			}
			if _, named := joined.Roster.NetworkName(); !named {
				t.Fatal("the Network's name was not pulled")
			}
			role, name, ok := joined.Roster.Admit(member)
			if !ok || role != keywire.RoleMember || name != "Tablet" {
				t.Fatal("unrelated member was not pulled")
			}
			dialerSink := newConnSink()
			dialer, err := keywire.New(keywire.Config{Domain: app.Domain, App: appName, Network: joined.Network, Keypair: joined.Keypair, Signer: joined.Signer, Roster: joined.Roster, Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{dialerSink.extension()}})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = dialer.Close() }()
			registerSink(dialer, dialerSink)
			if err := dialer.Connect(ctx(t), n.url, n.key); err != nil {
				t.Fatalf("joined Node not admitted: %v", err)
			}
			conn := connOf(t, dialer)
			eventually(t, func() bool {
				list := ownerList(t, n.dir)
				for _, owner := range list {
					if owner.Name == "Joined Node" {
						return owner.Path == "direct"
					}
				}
				return false
			})
			_ = conn.Close()
			eventually(t, func() bool {
				for _, owner := range ownerList(t, n.dir) {
					if owner.Name == "Joined Node" {
						return owner.Path == ""
					}
				}
				return false
			})
			// Starting the joined identity must not attempt a new genesis.
			again := start(t, joinedDir)
			if again.network != n.network || again.key != joined.Keypair.Public {
				t.Fatal("joined Node changed identity on startup")
			}
		})
	}
}

func TestJoinGuards(t *testing.T) {
	dir := shortDir(t)
	id, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := JoinConfig{Dir: dir, Out: io.Discard}
	if err := guardJoin(cfg); err != nil {
		t.Fatalf("unused genesis refused: %v", err)
	}
	if err := id.Roster.Grant(id.Signer, keywire.Grant{Kind: keywire.GrantMember, Noise: keywire.Key{9}, Name: "Tablet", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := guardJoin(cfg); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("guard: %v", err)
	}
	var out bytes.Buffer
	cfg.Force, cfg.Out = true, &out
	if err := guardJoin(cfg); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("Discarding network %.12s: 1 devices, 1 owners.\n", hex.EncodeToString(id.Network[:])); out.String() != want {
		t.Fatalf("discard report: %q", out.String())
	}
	n := start(t, dir)
	before, _ := os.ReadFile(filepath.Join(dir, "identity.json"))
	link, err := Ask(n.dir, "pair")
	if err != nil {
		t.Fatal(err)
	}
	if err := Join(ctx(t), cfg, strings.Fields(link)[0]); err == nil || !strings.Contains(err.Error(), "another Node is running") {
		t.Fatalf("running guard: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "identity.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("running Node's identity changed")
	}
}

// A Node joins through a relay when its invite names one, and keeps the
// relay to reach its Network by.
func TestJoinThroughARelay(t *testing.T) {
	relay := discoveryRelay(t)
	urls := []string{relay.url}
	hooks := (&publications{}).hooks()
	pages := watchPages(hooks)
	n := startWith(t, shortDir(t), Config{Relays: &urls, hooks: hooks})
	pages(t, 1)
	answer, err := Ask(n.dir, "pair")
	if err != nil {
		t.Fatal(err)
	}
	var link string
	for _, l := range strings.Fields(answer) {
		if read, _, err := app.ParseInviteLink(l); err == nil && read.Via != "" {
			link = l
		}
	}
	if link == "" {
		t.Fatalf("no relay link in %q", answer)
	}
	joinedDir := shortDir(t)
	out := &syncBuffer{}
	result := make(chan error, 1)
	go func() { result <- Join(ctx(t), JoinConfig{Dir: joinedDir, Name: "Far Node", Out: out}, link) }()
	var code string
	eventually(t, func() bool {
		_, rest, ok := strings.Cut(out.String(), "Code: ")
		code, _, _ = strings.Cut(rest, ".")
		return ok && code != ""
	})
	answerCode(t, n.dir, code, true)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	joined, err := loadIdentity(joinedDir)
	if err != nil || joined.Network != n.network {
		t.Fatalf("joined %v: %v", joined.Network, err)
	}
	if kept, err := loadRelays(joinedDir); err != nil || len(kept.URLs) != 1 || kept.URLs[0] != urls[0] {
		t.Fatalf("relays kept: %v, %v", kept.URLs, err)
	}
}
