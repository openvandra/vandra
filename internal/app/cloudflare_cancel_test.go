package app

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func cancelDeploy(t *testing.T, a *App) {
	t.Helper()
	if _, err := (cloudflareCanceller{a}).Query(context.Background(), device1, nil); err != nil {
		t.Fatal(err)
	}
}

func TestADeviceStopsADeployOrClearsItsFailure(t *testing.T) {
	r := &testRelays{}
	fake := &fakeDeployer{accounts: []CloudflareAccount{{ID: testAccount}}, hang: true}
	a := cloudflareNode(t, r, fake)
	runCloudflare(t, a)
	if _, err := connect(a, device1, testToken, testAccount); err != nil {
		t.Fatal(err)
	}
	settled(t, a, apppb.CloudflareState_CLOUDFLARE_STATE_DEPLOYING)
	cancelDeploy(t, a)
	row := settled(t, a, apppb.CloudflareState_CLOUDFLARE_STATE_IDLE)
	if row.Problem != 0 || len(r.urls()) != 0 {
		t.Fatalf("after cancelling: problem %v, list %v", row.Problem, r.urls())
	}
	if _, err := os.Stat(a.CloudflareFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a cancelled deploy kept the token")
	}

	// A failure stays until cleared; then another deploy may start.
	fake.mu.Lock()
	fake.hang, fake.fail = false, ErrCloudflareUnhealthy
	fake.mu.Unlock()
	if _, err := connect(a, device1, testToken, testAccount); err != nil {
		t.Fatal(err)
	}
	if row := settled(t, a, apppb.CloudflareState_CLOUDFLARE_STATE_FAILED); row.Problem != apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_UNHEALTHY {
		t.Fatalf("problem %v", row.Problem)
	}
	cancelDeploy(t, a)
	if row := settled(t, a, apppb.CloudflareState_CLOUDFLARE_STATE_IDLE); row.Problem != 0 {
		t.Fatalf("cleared, problem %v", row.Problem)
	}
}
