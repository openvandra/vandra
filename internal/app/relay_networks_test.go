package app

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"
)

// Letting another Network in reaches the Worker at once, through the Node
// holding the token, and stays through its later deploys.
func TestAnotherNetworkLetInIsServedByEveryDeploy(t *testing.T) {
	ctx := context.Background()
	other := strings.Repeat("ef", 32)
	r := &testRelays{info: RelaysInfo{URLs: []string{workerURL}, Cloudflare: map[string]CloudflareSource{workerURL: {Account: testAccount, Script: "vandra-relay"}}}}
	fake := &fakeDeployer{worker: CloudflareWorker{Exists: true, Current: true, Healthy: true, Built: 100}}
	a := cloudflareNode(t, r, fake)
	a.Build = 100
	keepToken(t, a)
	self, _ := a.Nodes.Self()
	own := hex.EncodeToString(self[:])
	fake.served = []string{own}

	if _, err := a.relaysControl([]string{"relays", "allow", workerURL, other}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.cf.poke:
	default:
		t.Fatal("the Worker was not checked after the list changed")
	}
	a.cloudflareChore(ctx)
	a.cloudflareChore(ctx)
	if got := fake.deployed(); len(got) != 1 || got[0] != testAccount+" "+own+","+other+" 100" {
		t.Fatalf("deployed %v", got)
	}
	// Deployed again, as by a newer build, it still serves the other.
	a.deployCloudflare(ctx, cloudflareJob{token: testToken, account: testAccount, script: "vandra-relay"})
	if got := r.RelaysInfo().Cloudflare[workerURL].Networks; len(got) != 1 || got[0] != other {
		t.Fatalf("after a redeploy the Worker serves %v too", got)
	}

	if _, err := a.relaysControl([]string{"relays", "disallow", workerURL, other}); err != nil {
		t.Fatal(err)
	}
	a.cloudflareChore(ctx)
	if got := fake.deployed(); len(got) != 3 || got[2] != testAccount+" "+own+" 100" {
		t.Fatalf("deployed %v after letting it out", got)
	}
}

func TestOnlyAWorkerLetsInOnlyWellFormedOtherNetworks(t *testing.T) {
	r := &testRelays{info: RelaysInfo{URLs: []string{workerURL, "wss://a.example/"}, Cloudflare: map[string]CloudflareSource{workerURL: {Account: testAccount, Script: "vandra-relay", Networks: manyNetworks(MaxWorkerNetworks)}}}}
	a := cloudflareNode(t, r, &fakeDeployer{})
	self, _ := a.Nodes.Self()
	for name, f := range map[string][]string{
		"uppercase":      {"relays", "allow", workerURL, strings.Repeat("AB", 32)},
		"short":          {"relays", "allow", workerURL, "abcd"},
		"its own":        {"relays", "allow", workerURL, hex.EncodeToString(self[:])},
		"a hand-added":   {"relays", "allow", "wss://a.example/", strings.Repeat("ab", 32)},
		"one too many":   {"relays", "allow", workerURL, strings.Repeat("ab", 32)},
		"none such":      {"relays", "allow", "wss://none.example/", strings.Repeat("ab", 32)},
		"disallow wrong": {"relays", "disallow", workerURL, "xyz"},
	} {
		if _, err := a.relaysControl(f); err == nil {
			t.Errorf("took %s", name)
		}
	}
	if r.calls != 0 {
		t.Fatalf("the list changed %d times", r.calls)
	}
}
