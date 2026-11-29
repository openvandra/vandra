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
