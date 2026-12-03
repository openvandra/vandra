package node

import (
	"errors"
	"github.com/Bowl42/vandra/internal/admission"
	"github.com/Bowl42/vandra/internal/admission/oidc"
	"github.com/Bowl42/vandra/internal/router"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app"
)

// passwordNode starts a Node taking knocks on one fake local-network
// address, and gives that address and its password's setter and checker.
func passwordNode(t *testing.T) (*running, *publications, string, app.Password, *entry) {
	t.Helper()
	var set app.Password
	var e *entry
	n, published, lan := knockingNodeWith(t, func(h *nodeHooks) {
		h.password = func(s app.Password, en *entry) { set, e = s, en }
	})
	return n, published, strings.Replace(lan, "http://", "ws://", 1) + "ws", set, e
}

func knock(t *testing.T, n *running, url, password string) (keywire.Keypair, error) {
	t.Helper()
	kp, _ := keywire.GenerateKeypair()
	req := keywire.PairRequest{Kind: keywire.PairDevice, Name: "Phone", Data: encodePairData(pairData{OS: "android", Password: password})}
	_, err := client(t, n.network, kp).Pair(ctx(t), url, n.key, nil, req, nil)
	return kp, err
}

func TestAKnockWithTheNodesPasswordIsLetInAtOnce(t *testing.T) {
	n, published, url, set, _ := passwordNode(t)
	if on, err := set.SetPassword("open sesame"); err != nil || !on {
		t.Fatalf("set: %v %v", on, err)
	}
	kp, err := knock(t, n, url, "open sesame")
	if err != nil {
		t.Fatal(err)
	}
	if member, _ := published.manager.Standing(kp.Public.String()); !member {
		t.Fatal("let in by password, yet not a member")
	}
	found := false
	for _, d := range deviceList(t, n.dir) {
		if d.Key == kp.Public.String() {
			found = d.AdmissionPlugin == "password" && d.AdmissionSubject == ""
		}
	}
	if !found {
		t.Fatal("password admission was not recorded")
	}
	if len(published.pending()) != 0 {
		t.Fatal("a knock with the password waited for a person")
	}
}

func TestPasswordRequiresHumanApproval(t *testing.T) {
	for _, mode := range []string{"disabled", "wrong", "changed", "cleared"} {
		t.Run(mode, func(t *testing.T) {
			n, published, url, set, e := passwordNode(t)
			for _, invalid := range []string{"short", strings.Repeat("x", maxPassword+1)} {
				if _, err := set.SetPassword(invalid); !errors.Is(err, app.ErrPassword) {
					t.Fatalf("invalid password: %v", err)
				}
			}
			if e.enabled() {
				t.Fatal("invalid password enabled plugin")
			}
			password := "open sesame"
			if mode != "disabled" {
				if _, err := set.SetPassword(password); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "wrong":
				password = "wrong guess"
			case "changed":
				if _, err := set.SetPassword("another one"); err != nil {
					t.Fatal(err)
				}
			case "cleared":
				if _, err := set.SetPassword(""); err != nil {
					t.Fatal(err)
				}
			}
			kp, _ := keywire.GenerateKeypair()
			c := client(t, n.network, kp)
			done := make(chan error, 1)
			go func() {
				_, err := c.Pair(ctx(t), url, n.key, nil, keywire.PairRequest{Kind: keywire.PairDevice, Name: "Phone", Data: encodePairData(pairData{Password: password})}, nil)
				done <- err
			}()
			eventually(t, func() bool { return len(published.pending()) == 1 })
			if member, _ := published.manager.Standing(kp.Public.String()); member {
				t.Fatal("plugin admitted invalid evidence")
			}
			published.manager.AnswerPairing(published.pending()[0].ID, true)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if member, _ := published.manager.Standing(kp.Public.String()); !member {
				t.Fatal("human approval failed")
			}
			for _, d := range deviceList(t, n.dir) {
				if d.AdmissionPlugin != "" || d.AdmissionSubject != "" {
					t.Fatal("human approval recorded as plugin admission")
				}
			}
		})
	}
}

// The test executable serves the same shipped plugin as the command, in a
// subprocess with synthetic state only.
func init() {
	if len(os.Args) == 3 && os.Args[1] == "router-plugin" && os.Args[2] == "sticky" {
		if router.ServeSticky(os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) == 3 && os.Args[1] == "admission-plugin" && os.Args[2] == "oidc" {
		if oidc.Serve(os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) == 3 && os.Args[1] == "admission-plugin" && os.Args[2] == "password" {
		if admission.ServePassword(os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}

func TestStatusReadersDoNotOccupyPasswordVerifier(t *testing.T) {
	e, err := loadEntry(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer e.plugin.Close()
	if err := e.change("open sesame"); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	failed := make(chan struct{}, 8)
	var readers sync.WaitGroup
	for range 8 {
		readers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					if !e.enabled() {
						failed <- struct{}{}
						return
					}
					runtime.Gosched()
				}
			}
		})
	}
	defer func() { close(stop); readers.Wait() }()
	for range 10 {
		decision, err := e.plugin.Verify(t.Context(), admission.Verification{Evidence: []byte("open sesame"), DevicePublicKey: (keywire.Key{7}).String()})
		if err != nil || !decision.Allow {
			t.Fatalf("status readers interfered with verify: %+v %v", decision, err)
		}
	}
	select {
	case <-failed:
		t.Fatal("status changed during verification")
	default:
	}
}
