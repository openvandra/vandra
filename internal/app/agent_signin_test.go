package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// signingGate signs in by showing url and code.
type signingGate struct {
	*gate
	url string
}

func (g signingGate) SignIn(_ context.Context, challenge func(SignInChallenge) error) (bool, string, error) {
	if err := challenge(SignInChallenge{URL: g.url, Code: "WXYZ-1234", Expires: time.Now().Add(time.Minute)}); err != nil {
		return false, "", err
	}
	return true, "", nil
}

func signInEvents(t *testing.T, m *manager, agent string) ([]*apppb.AgentSignInEvent, error) {
	t.Helper()
	var got []*apppb.AgentSignInEvent
	err := m.SignIn(t.Context(), Origin{Kind: OriginDevice}, &apppb.AgentSignIn{Agent: agent}, func(e *apppb.AgentSignInEvent) error {
		got = append(got, e)
		return nil
	})
	return got, err
}

func TestASignInSendsTheCodeThenHowItEnded(t *testing.T) {
	f, machine := newManagedWith(t, func(_ *manager, machine *fakeMachine) {
		machine.wrap = func(g *gate) Agent { return signingGate{g, "https://vendor.example/device"} }
	})
	machine.install("alpha", "aaaaaaaaaaaaaaaa", "1")
	f.app.mgr.reconcile(f.ctx)
	// Only the agent that can sign in offers it.
	for id, want := range map[string]bool{"alpha": true, "gate": false} {
		var row apppb.Agent
		if err := proto.Unmarshal(f.rows(agents)[id], &row); err != nil || row.GetSignIn() != want {
			t.Fatalf("%s's row says sign_in %v, %v", id, row.GetSignIn(), err)
		}
	}
	got, err := signInEvents(t, f.app.mgr, "alpha")
	if err != nil || len(got) != 2 || got[0].GetChallenge().GetCode() != "WXYZ-1234" || !got[1].GetDone().GetSignedIn() {
		t.Fatalf("events %v, %v", got, err)
	}
	var rej *state.Rejection
	if _, err := signInEvents(t, f.app.mgr, "gate"); !errors.As(err, &rej) || rej.Code != "unsupported" {
		t.Fatalf("an agent that cannot sign in: %v", err)
	}
}

func TestASignInPageThatIsNotHTTPSIsNeverSent(t *testing.T) {
	f, machine := newManagedWith(t, func(_ *manager, machine *fakeMachine) {
		machine.wrap = func(g *gate) Agent { return signingGate{g, "http://vendor.example/device"} }
	})
	machine.install("alpha", "aaaaaaaaaaaaaaaa", "1")
	f.app.mgr.reconcile(f.ctx)
	got, err := signInEvents(t, f.app.mgr, "alpha")
	if err != nil || len(got) != 1 || got[0].GetDone().GetSignedIn() || got[0].GetDone().GetProblem() == "" {
		t.Fatalf("events %v, %v", got, err)
	}
}

// slowSignIn signs in once told to finish.
type slowSignIn struct {
	*gate
	entered, finish chan struct{}
}

func (g slowSignIn) SignIn(ctx context.Context, _ func(SignInChallenge) error) (bool, string, error) {
	g.entered <- struct{}{}
	select {
	case <-g.finish:
		return true, "", nil
	case <-ctx.Done():
		return false, "", ctx.Err()
	}
}

func TestASignInAndAnUpdateWaitForEachOther(t *testing.T) {
	entered, finish := make(chan struct{}, 1), make(chan struct{})
	f, machine := newManagedWith(t, func(_ *manager, machine *fakeMachine) {
		machine.wrap = func(g *gate) Agent { return slowSignIn{g, entered, finish} }
	})
	machine.install("alpha", alphaInst, "1")
	f.app.mgr.reconcile(f.ctx)
	// An update holds the agent: the sign-in waits for it.
	_, release, err := f.app.holdAgent("alpha")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := signInEvents(t, f.app.mgr, "alpha")
		done <- err
	}()
	select {
	case <-entered:
		t.Fatal("a sign-in ran while an update held the agent")
	case <-time.After(50 * time.Millisecond):
	}
	release()
	<-entered
	// Signing in, it holds what an update waits on.
	if n := f.app.gens.leasedWhere(func(g *generation) bool { return g.ID == "alpha" }); n != 1 {
		t.Fatalf("a sign-in under way holds %d leases", n)
	}
	close(finish)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := f.app.gens.leasedWhere(func(g *generation) bool { return g.ID == "alpha" }); n != 0 {
		t.Fatalf("a sign-in ended holds %d leases", n)
	}
}
