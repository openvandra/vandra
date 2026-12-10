package app

import (
	"context"
	"errors"
	"log/slog"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	connectCloudflareQuery    = "relay.connectCloudflare"
	disconnectCloudflareQuery = "relay.disconnectCloudflare"
	cancelCloudflareQuery     = "relay.cancelCloudflare"
	maxCloudflareAccountName  = 100
	// maxCloudflareZones bounds the domains answered to choose from.
	maxCloudflareZones = 200
)

// cloudflareConnector answers "relays.cloudflare.connect". Only the
// Network's devices may ask: the token is theirs to give.
type cloudflareConnector struct{ a *App }

func (q cloudflareConnector) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	a := q.a
	if !device(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's devices connect Cloudflare"}
	}
	if !a.cloudflareReady() || !a.Cloudflare.Available() {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node cannot deploy the relay Worker"}
	}
	var m apppb.ConnectCloudflare
	if proto.Unmarshal(args, &m) != nil || !validCloudflareToken(m.GetToken()) || m.GetAccount() != "" && !cloudflareAccount.MatchString(m.GetAccount()) {
		return nil, invalid("malformed Cloudflare token or account")
	}
	if m.GetPlaced() && !validCloudflarePlace(m.GetZone(), m.GetHost()) || !m.GetPlaced() && (m.GetZone() != "" || m.GetHost() != "") {
		return nil, invalid("malformed host for the relay Worker")
	}
	held, err := a.Relays.SharedRelays()
	if err != nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node's relays are fixed"}
	}
	if len(held.URLs) >= MaxRelays && !hasWorker(held) {
		return nil, invalid("the relay list is full")
	}
	if !a.cf.claim() {
		return nil, errors.New("a relay Worker deploy is under way")
	}
	account := m.GetAccount()
	if account == "" {
		accounts, err := a.Cloudflare.Accounts(ctx, m.GetToken())
		if err == nil && len(accounts) == 0 {
			err = ErrCloudflareNoAccount
		}
		if err != nil {
			a.cloudflareFailed(cloudflareProblem(err))
			return q.answer(nil)
		}
		if len(accounts) > 1 {
			slog.Info("relay Worker token reaches several accounts", "accounts", len(accounts))
			a.cf.release()
			return q.answer(accounts)
		}
		account = accounts[0].ID
	}
	if !m.GetPlaced() {
		zones, err := a.Cloudflare.Zones(ctx, m.GetToken(), account)
		denied := errors.Is(err, ErrCloudflarePermission)
		if err != nil && !denied {
			a.cloudflareFailed(cloudflareProblem(err))
			return q.answer(nil)
		}
		a.cf.release()
		return q.place(account, zones, denied)
	}
	a.cf.deploying(m.GetHost())
	// claim keeps the queue empty for this one job.
	a.cf.jobs <- cloudflareJob{token: m.GetToken(), account: account, zone: m.GetZone(), host: m.GetHost(), add: true}
	return q.answer(nil)
}

// place asks where the Worker answers in account: on workers.dev, or at a
// host in one of zones.
func (q cloudflareConnector) place(account string, zones []CloudflareZone, denied bool) ([]byte, error) {
	out := &apppb.CloudflareConnect{Relays: q.a.relaysRow(q.a.Relays.RelaysInfo()), Place: true, Account: account, ZonesDenied: denied}
	for _, z := range zones {
		if len(out.Zones) < maxCloudflareZones && validCloudflarePlace(z.ID, "relay."+z.Name) {
			out.Zones = append(out.Zones, &apppb.CloudflareZone{Id: z.ID, Name: z.Name})
		}
	}
	return proto.Marshal(out)
}

func (q cloudflareConnector) answer(accounts []CloudflareAccount) ([]byte, error) {
	out := &apppb.CloudflareConnect{Relays: q.a.relaysRow(q.a.Relays.RelaysInfo())}
	for _, c := range accounts {
		if cloudflareAccount.MatchString(c.ID) {
			out.Accounts = append(out.Accounts, &apppb.CloudflareAccount{Id: c.ID, Name: truncate(c.Name, maxCloudflareAccountName)})
		}
	}
	return proto.Marshal(out)
}

// cloudflareDisconnector answers "relays.cloudflare.disconnect" on any
// Node holding the Network's token, and has every Node forget it.
type cloudflareDisconnector struct{ a *App }

func (q cloudflareDisconnector) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	a := q.a
	if !device(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's devices disconnect Cloudflare"}
	}
	var m apppb.DisconnectCloudflare
	if proto.Unmarshal(args, &m) != nil {
		return nil, invalid("malformed query")
	}
	if !a.cloudflareReady() {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node holds no Cloudflare token"}
	}
	if !a.cf.claim() {
		return nil, errors.New("a relay Worker deploy is under way")
	}
	held := a.heldCloudflare()
	if !held.live() {
		a.cf.release()
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node holds no Cloudflare token"}
	}
	if m.GetDeleteWorker() {
		if err := a.Cloudflare.Remove(ctx, held.Token, held.Account, held.Script); err != nil {
			a.cf.release()
			p := cloudflareProblem(err)
			switch p {
			case apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_TOKEN,
				apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_PERMISSION,
				apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_NEWER:
				return nil, &state.Rejection{Code: "unavailable", Message: cloudflareProblemText(p)}
			default:
				return nil, errors.New(cloudflareProblemText(p))
			}
		}
	}
	_, err := a.editRelays(func(held SharedRelays) (SharedRelays, bool, error) {
		next, changed := withoutWorkers(held)
		return next, changed, nil
	})
	if err != nil && !errors.Is(err, ErrRelaysFixed) {
		a.cf.release()
		return nil, errors.New("the relay list was not changed")
	}
	if err := a.changeCloudflare(cloudflareToken{Removed: true}); err != nil {
		a.cf.release()
		return nil, errors.New("the Cloudflare token was not forgotten")
	}
	a.cf.settle(apppb.CloudflareState_CLOUDFLARE_STATE_IDLE, 0)
	return proto.Marshal(a.relaysRow(a.Relays.RelaysInfo()))
}

// cloudflareCanceller answers "relays.cloudflare.cancel": it stops the
// deploy under way, or clears the last one's failure.
type cloudflareCanceller struct{ a *App }

func (q cloudflareCanceller) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	a := q.a
	if !device(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's devices cancel a deploy"}
	}
	var m apppb.CancelCloudflare
	if proto.Unmarshal(args, &m) != nil {
		return nil, invalid("malformed query")
	}
	if !a.cloudflareReady() {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node does not deploy the relay Worker"}
	}
	a.cf.cancel()
	return proto.Marshal(a.relaysRow(a.Relays.RelaysInfo()))
}

// cloudflareProblemText says what went wrong without anything Cloudflare
// sent back.
func cloudflareProblemText(p apppb.CloudflareProblem) string {
	switch p {
	case apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_TOKEN:
		return "Cloudflare does not accept the token"
	case apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_PERMISSION:
		return "the Cloudflare token lacks a permission"
	case apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_NEWER:
		return "a newer build of Vandra deployed the relay Worker"
	}
	return "Cloudflare could not be reached"
}
