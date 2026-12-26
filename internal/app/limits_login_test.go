package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func loginFixture(t *testing.T) (*fixture, string) {
	f, _ := newMessagingFixture(t, withBridges(t), func(a *App) {
		a.gens.register(Offered{ID: "claude", Name: "Claude", Agent: &scopedAccountEngine{a.agent("gate").(*caller)}}, "")
	})
	f.must("provider.save", &apppb.SaveProvider{Id: account, Name: "Synthetic", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, Secret: tokenSecret, Local: true})
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	return f, token
}

func TestLimitsListLogin(t *testing.T) {
	f, token := loginFixture(t)
	check := func(want string) {
		t.Helper()
		if got := readPlans(t, f, token)[account]["loginStatus"]; got != want {
			t.Fatalf("MCP loginStatus = %v, want %s", got, want)
		}
		code, out := f.api(loopback, token, "limits.list", "{}")
		if code != 200 {
			t.Fatalf("HTTP %d", code)
		}
		for _, item := range out["providers"].([]any) {
			row := item.(map[string]any)
			if row["id"] == account && row["loginStatus"] == want {
				return
			}
		}
		t.Fatalf("HTTP missing loginStatus %s", want)
	}
	check("unknown")
	started := time.Now().Add(-time.Minute).UnixMilli()
	record := func(err error) {
		t.Helper()
		status := apppb.TurnStatus_TURN_STATUS_COMPLETED
		if err != nil {
			status = apppb.TurnStatus_TURN_STATUS_FAILED
		}
		login := turnLogin(status, &apppb.TurnUsage{Requests: 1, Output: 10}, err)
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			return recordLogin(tx, "claude", &Provider{ID: account, Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT}, "", started, login)
		}); err != nil {
			t.Fatal(err)
		}
	}
	record(nil)
	check("valid")
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if planLogin(tx, account, time.Now().Add(11*time.Minute)) != apppb.PlanLogin_unknown {
			t.Error("old model call still counts as a login")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	record(ErrOAuthExpired)
	check("expired")
	record(ErrOAuthRevoked)
	record(nil)
	check("revoked")
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return tx.Put(sharePrivate, planLoginKey+account, []byte{0xff})
	}); err != nil {
		t.Fatal(err)
	}
	check("unknown")
}

func TestLimitsLoginAfterDenial(t *testing.T) {
	failed := turnLogin(apppb.TurnStatus_TURN_STATUS_FAILED, nil, errors.New("network unavailable"))
	succeeded := turnLogin(apppb.TurnStatus_TURN_STATUS_COMPLETED, &apppb.TurnUsage{Requests: 1, Output: 10}, nil)
	const replaceKey = apppb.PlanLogin_STATUS_UNSPECIFIED
	for _, tc := range []struct {
		name         string
		denial, next apppb.PlanLogin_Status
		want         string
	}{
		{"revoked then unrelated failure", apppb.PlanLogin_revoked, failed, "revoked"},
		{"expired then unrelated failure", apppb.PlanLogin_expired, failed, "expired"},
		{"revoked then later success", apppb.PlanLogin_revoked, succeeded, "valid"},
		{"revoked then key replacement", apppb.PlanLogin_revoked, replaceKey, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, token := loginFixture(t)
			p := &Provider{ID: account, Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT}
			if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
				return recordLogin(tx, "claude", p, "", time.Now().UnixMilli(), tc.denial)
			}); err != nil {
				t.Fatal(err)
			}
			if got := readPlans(t, f, token)[account]["loginStatus"]; got != tc.denial.String() {
				t.Fatalf("initial denial = %v", got)
			}
			if tc.next == replaceKey {
				f.must("provider.save", &apppb.SaveProvider{Id: account, Name: "Synthetic", Kind: p.Kind, Secret: tokenSecret + "-replacement", Local: true})
			} else if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
				previous, _ := readLogin(tx, account)
				started := previous.GetObservedAtMs() + 1
				return recordLogin(tx, "claude", p, "", started, tc.next)
			}); err != nil {
				t.Fatal(err)
			}
			if got := readPlans(t, f, token)[account]["loginStatus"]; got != tc.want {
				t.Fatalf("loginStatus = %v, want %s", got, tc.want)
			}
		})
	}
}

type partialOutputGate struct{ *gate }

func (g partialOutputGate) Project(line []byte) ([]*apppb.Item, error) {
	items, err := g.gate.Project(line)
	if err != nil {
		return nil, err
	}
	return append(items, usageItem("partial", 0)), nil
}

func TestStoppedTurnDoesNotConfirmLogin(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return partialOutputGate{g} })
	create(f)
	f.must("session.send", send("partial"))
	f.started("partial")
	f.agent.release <- ErrTurnStopped
	f.waitIdle(sid)
	if f.lastTurn(sid) != "TURN_STATUS_COMPLETED" || f.turn(1).GetUsage().GetOutput() == 0 {
		t.Fatal("expected a completed turn with partial model usage")
	}
	if f.rows(sharePrivate)[planLoginKey+"home:gate"] != nil {
		t.Error("a user stop recorded login evidence")
	}
}

type unreadableLoginTx struct{ state.Tx }

func (tx unreadableLoginTx) Get(collection, id string) ([]byte, bool, error) {
	if collection == sharePrivate && id == planLoginKey+account {
		return nil, false, errors.New("read failed")
	}
	return tx.Tx.Get(collection, id)
}

func TestUnreadableLoginCannotBeReplacedBySuccess(t *testing.T) {
	f, token := loginFixture(t)
	p := &Provider{ID: account, Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT}
	started := time.Now().Add(-time.Minute).UnixMilli()
	limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := recordLogin(tx, "claude", p, "", started, apppb.PlanLogin_revoked); err != nil {
			return err
		}
		return recordLogin(unreadableLoginTx{tx}, "claude", p, "", started, apppb.PlanLogin_valid)
	}))
	if got := readPlans(t, f, token)[account]["loginStatus"]; got != "revoked" {
		t.Errorf("read failure lost denial: %v", got)
	}
	limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := tx.Put(sharePrivate, planLoginKey+account, []byte{0xff}); err != nil {
			return err
		}
		return recordLogin(tx, "claude", p, "", started, apppb.PlanLogin_valid)
	}))
	if got := readPlans(t, f, token)[account]["loginStatus"]; got != "unknown" {
		t.Errorf("malformed evidence allowed login: %v", got)
	}
}

type cancelledDenialGate struct{ *gate }

func (g cancelledDenialGate) Turn(ctx context.Context, _ SessionRef, p Prompt, out Output) error {
	out.Submitted()
	g.started <- p.Text
	<-ctx.Done()
	return ErrOAuthRevoked
}

func TestCancelledTurnInvalidatesPreviousLogin(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return cancelledDenialGate{g} })
	create(f)
	const id = "home:gate"
	limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, sharePrivate, planLoginKey+id, &apppb.PlanLogin{Status: apppb.PlanLogin_valid, ObservedAtMs: time.Now().UnixMilli()})
	}))
	f.must("session.send", send("cancel"))
	f.started("cancel")
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_CANCELLED" {
		t.Fatalf("turn outcome = %s", got)
	}
	limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error {
		if got := planLogin(tx, id, time.Now()); got != apppb.PlanLogin_revoked {
			t.Errorf("login after cancellation = %v", got)
		}
		return nil
	}))
}
