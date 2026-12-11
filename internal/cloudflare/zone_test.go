package cloudflare

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"
)

func TestDeployAtAHostOfItsOwn(t *testing.T) {
	f, c := newFake(t)
	f.zones = append(f.zones, Zone{ID: "not-an-id", Name: "bad.test"})
	ctx := context.Background()
	zones, err := c.zones(ctx, fakeAccount)
	if err != nil || !slices.Equal(zones, []Zone{{ID: fakeZone, Name: "example.test"}}) {
		t.Fatalf("zones %v, %v", zones, err)
	}
	var stages []Stage
	got, err := c.deploy(ctx, Options{Network: fakeNetwork, Zone: fakeZone, Host: "relay.example.test", Progress: func(s Stage) { stages = append(stages, s) }})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stages, []Stage{StageChecking, StageUploading, StageRouting, StageAnswering}) {
		t.Fatalf("stages %v", stages)
	}
	if got.URL != "wss://relay.example.test/" || f.hosts["relay.example.test"] != DefaultScript || !f.enabled[DefaultScript] {
		t.Fatalf("deployed at %q, hosts %v, workers.dev %v", got.URL, f.hosts, f.enabled[DefaultScript])
	}
}

func TestAHostCloudflareRefusesFailsTheDeploy(t *testing.T) {
	f, c := newFake(t)
	f.fail["PUT /accounts/"+fakeAccount+"/workers/domains"] = fakeError{http.StatusConflict, 100117, "Hostname already has externally managed DNS records"}
	_, err := c.deploy(context.Background(), Options{Network: fakeNetwork, Zone: fakeZone, Host: "relay.example.test"})
	if !errors.Is(err, ErrHostname) {
		t.Fatalf("deploy: %v", err)
	}
	f.fail["PUT /accounts/"+fakeAccount+"/workers/domains"] = fakeError{http.StatusForbidden, 10000, "Authentication error"}
	if _, err := c.deploy(context.Background(), Options{Network: fakeNetwork, Zone: fakeZone, Host: "relay.example.test"}); !errors.Is(err, ErrPermission) || errors.Is(err, ErrHostname) {
		t.Fatalf("deploy without the permission: %v", err)
	}
	for _, host := range []string{"Relay.example.test", "example", "relay..example.test", "-relay.example.test"} {
		if _, err := c.deploy(context.Background(), Options{Network: fakeNetwork, Zone: fakeZone, Host: host}); err == nil {
			t.Fatalf("deployed at %q", host)
		}
	}
}

// A Worker answering at its own host is deployed where workers.dev is
// blocked, as some networks block it by dropping what is sent there.
func TestAWorkerAnsweringAtItsHostIsDeployedWhereWorkersDevIsBlocked(t *testing.T) {
	f, c := newFake(t)
	f.workersDevCut = true
	got, err := c.deploy(context.Background(), Options{Network: fakeNetwork, Zone: fakeZone, Host: "relay.example.test"})
	if err != nil || got.Unreached || got.URL != "wss://relay.example.test/" {
		t.Fatalf("deployed %+v, %v", got, err)
	}
	c.healthWait = 50 * time.Millisecond
	if _, err := c.deploy(context.Background(), Options{Network: fakeNetwork}); !errors.Is(err, ErrUnhealthy) {
		t.Fatalf("a Worker without a host of its own, at a blocked workers.dev: %v", err)
	}
}

// An answer at the host from another deployment, as its routing may still
// reach the Worker as it was, does not stand for this one.
func TestAnotherDeploymentAnsweringAtTheHostFailsTheDeploy(t *testing.T) {
	f, c := newFake(t)
	f.workersDevCut = true
	f.hostAnswers = "0123456789abcdef-0123456789abcdef"
	c.healthWait = 50 * time.Millisecond
	if _, err := c.deploy(context.Background(), Options{Network: fakeNetwork, Zone: fakeZone, Host: "relay.example.test"}); !errors.Is(err, ErrUnhealthy) || !errors.Is(err, ErrHealthDeployment) {
		t.Fatalf("deploy: %v", err)
	}
}

// Another relay of the Network, serving the same, answering at a host its
// routing still reaches does not stand for the Worker deployed there.
func TestAnotherRelayOfTheNetworkAnsweringAtTheHostFailsTheDeploy(t *testing.T) {
	f, c := newFake(t)
	if _, err := c.deploy(context.Background(), Options{Network: fakeNetwork, Script: "relay-a"}); err != nil {
		t.Fatal(err)
	}
	f.workersDevCut = true
	f.hostAnswers = f.deployments["relay-a"]
	c.healthWait = 50 * time.Millisecond
	if _, err := c.deploy(context.Background(), Options{Network: fakeNetwork, Script: "relay-b", Zone: fakeZone, Host: "relay.example.test"}); !errors.Is(err, ErrUnhealthy) {
		t.Fatalf("deploy: %v", err)
	}
}

// Where workers.dev is blocked, an inspection finds the Worker running at
// a host of its own, as itself only.
func TestInspectingAWorkerAtItsHostWhereWorkersDevIsBlocked(t *testing.T) {
	f, c := newFake(t)
	f.workersDevCut = true
	if _, err := c.deploy(context.Background(), Options{Network: fakeNetwork, Zone: fakeZone, Host: "relay.example.test"}); err != nil {
		t.Fatal(err)
	}
	if w, err := c.inspect(context.Background(), fakeAccount, ""); err != nil || !w.Healthy {
		t.Fatalf("inspected %+v, %v", w, err)
	}
	f.mu.Lock()
	f.hostAnswers = "0123456789abcdef-relay-0123456789abcdef"
	f.mu.Unlock()
	c.inspectWait = 50 * time.Millisecond
	if w, err := c.inspect(context.Background(), fakeAccount, ""); err != nil || w.Healthy {
		t.Fatalf("inspected %+v, %v with another deployment at its host", w, err)
	}
}

// A Worker that runs, at a host this machine cannot reach yet, is deployed
// and says so; one that does not run fails.
func TestAWorkerRunningAtAHostUnreachedHereIsDeployed(t *testing.T) {
	f, c := newFake(t)
	f.hostsCut = true
	c.hostWait = 50 * time.Millisecond
	got, err := c.deploy(context.Background(), Options{Network: fakeNetwork, Zone: fakeZone, Host: "relay.example.test"})
	if err != nil || !got.Unreached || got.URL != "wss://relay.example.test/" {
		t.Fatalf("deployed %+v, %v", got, err)
	}
	f.setHealthy(false)
	c.healthWait = 50 * time.Millisecond
	if _, err := c.deploy(context.Background(), Options{Network: fakeNetwork, Zone: fakeZone, Host: "relay.example.test"}); !errors.Is(err, ErrUnhealthy) {
		t.Fatalf("a Worker that does not run: %v", err)
	}
}
