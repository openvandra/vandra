package app

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const testZone = "fedcba9876543210fedcba9876543210"

func TestTheWorkerAnswersAtTheHostChosenAndKeepsItThroughARedeploy(t *testing.T) {
	r := &testRelays{}
	fake := &fakeDeployer{accounts: []CloudflareAccount{{ID: testAccount}}, zones: []CloudflareZone{{ID: testZone, Name: "example.test"}}}
	a := cloudflareNode(t, r, fake)
	runCloudflare(t, a)

	// Not placed yet: the account's zones, and nothing deployed or kept.
	answer, err := connectAt(a, device1, &apppb.ConnectCloudflare{Token: testToken})
	if err != nil || !answer.Place || answer.Account != testAccount || len(answer.Zones) != 1 || answer.Zones[0].Name != "example.test" {
		t.Fatalf("place %v, %v", answer, err)
	}
	if _, err := os.Stat(a.CloudflareFile); !errors.Is(err, os.ErrNotExist) || len(fake.deployed()) != 0 {
		t.Fatal("deployed or kept the token before a place was chosen")
	}

	if _, err := connectAt(a, device1, &apppb.ConnectCloudflare{Token: testToken, Account: testAccount, Placed: true, Zone: testZone, Host: "relay.example.test"}); err != nil {
		t.Fatal(err)
	}
	settled(t, a, apppb.CloudflareState_CLOUDFLARE_STATE_DONE)
	if got := r.urls(); !slices.Equal(got, []string{"wss://relay.example.test/"}) {
		t.Fatalf("list %v", got)
	}
	if held := a.heldCloudflare(); held.Zone != testZone || held.Host != "relay.example.test" {
		t.Fatalf("kept %q %q", held.Zone, held.Host)
	}

	// Gone from the account, the Worker comes back at the same host.
	fake.mu.Lock()
	fake.worker = CloudflareWorker{}
	fake.mu.Unlock()
	a.cf.poke <- struct{}{}
	for deadline := time.Now().Add(5 * time.Second); len(fake.deployed()) < 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not deployed again")
		}
	}
	settled(t, a, apppb.CloudflareState_CLOUDFLARE_STATE_DONE)
	if got := r.urls(); !slices.Equal(got, []string{"wss://relay.example.test/"}) {
		t.Fatalf("list after the redeploy %v", got)
	}
}

func TestAPlaceIsCheckedAndATokenWithoutZonesStillDeploys(t *testing.T) {
	r := &testRelays{}
	fake := &fakeDeployer{accounts: []CloudflareAccount{{ID: testAccount}}, zonesDenied: true}
	a := cloudflareNode(t, r, fake)
	runCloudflare(t, a)
	for _, m := range []*apppb.ConnectCloudflare{
		{Token: testToken, Placed: true, Zone: testZone, Host: "Relay.example.test"},
		{Token: testToken, Placed: true, Zone: testZone, Host: "example"},
		{Token: testToken, Placed: true, Host: "relay.example.test"},
		{Token: testToken, Placed: true, Zone: testZone},
		{Token: testToken, Zone: testZone, Host: "relay.example.test"},
	} {
		_, err := connectAt(a, device1, m)
		refusedAs(t, "invalid", err)
	}
	answer, err := connectAt(a, device1, &apppb.ConnectCloudflare{Token: testToken})
	if err != nil || !answer.Place || !answer.ZonesDenied || len(answer.Zones) != 0 {
		t.Fatalf("place %v, %v", answer, err)
	}
	if _, err := connectAt(a, device1, &apppb.ConnectCloudflare{Token: testToken, Account: testAccount, Placed: true}); err != nil {
		t.Fatal(err)
	}
	settled(t, a, apppb.CloudflareState_CLOUDFLARE_STATE_DONE)
	if got := r.urls(); !slices.Equal(got, []string{workerURL}) || len(fake.deployed()) != 1 {
		t.Fatalf("list %v", got)
	}
}

// A Worker that runs, at a host this Node does not reach, goes on the list
// for the Nodes that do, and says so here until dismissed.
func TestAWorkerThisNodeDoesNotReachIsListedAndSaysSo(t *testing.T) {
	r := &testRelays{}
	fake := &fakeDeployer{accounts: []CloudflareAccount{{ID: testAccount}}, zones: []CloudflareZone{{ID: testZone, Name: "example.test"}}, unreached: true}
	a := cloudflareNode(t, r, fake)
	runCloudflare(t, a)
	if _, err := connectAt(a, device1, &apppb.ConnectCloudflare{Token: testToken, Account: testAccount, Placed: true, Zone: testZone, Host: "relay.example.test"}); err != nil {
		t.Fatal(err)
	}
	row := settled(t, a, apppb.CloudflareState_CLOUDFLARE_STATE_DONE)
	if row.Problem != apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_UNREACHED || !slices.Equal(r.urls(), []string{"wss://relay.example.test/"}) || !a.heldCloudflare().live() {
		t.Fatalf("problem %v, list %v", row.Problem, r.urls())
	}
	cancelDeploy(t, a)
	if row := a.cloudflareRow(); row.Problem != 0 || !slices.Equal(r.urls(), []string{"wss://relay.example.test/"}) {
		t.Fatalf("dismissed: problem %v, list %v", row.Problem, r.urls())
	}
}
