package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// Cloudflare deploys the relay Worker into a Cloudflare account with an API
// token, however the token was obtained. Its errors match the
// ErrCloudflare ones where they apply; their text is never shown.
type Cloudflare interface {
	// Available tells whether this Node carries the Worker to deploy.
	Available() bool
	// TokenURL opens Cloudflare's form for a token a deploy can use.
	TokenURL() string
	// Accounts checks the token and lists the accounts it reaches.
	Accounts(ctx context.Context, token string) ([]CloudflareAccount, error)
	// Zones lists the account's domains, where the Worker can answer at a
	// host of its own.
	Zones(ctx context.Context, token, account string) ([]CloudflareZone, error)
	// Deploy uploads the Worker serving networks, this Network's id first,
	// to at, marked with the build stamp built, and waits until it answers,
	// telling progress each stage it reaches.
	Deploy(ctx context.Context, token string, at CloudflareTarget, networks []string, built int64, progress func(CloudflareStage)) (CloudflareDeployment, error)
	// Inspect reports the Worker named script, or the default if empty, in
	// account, and whether it serves networks as Deploy takes them.
	Inspect(ctx context.Context, token, account, script string, networks []string) (CloudflareWorker, error)
	// Remove deletes the Worker; one already gone is not an error.
	Remove(ctx context.Context, token, account, script string) error
	// WorkersDevMisdirected tells whether this machine's resolver gives
	// wrong answers for workers.dev.
	WorkersDevMisdirected(ctx context.Context) bool
}

type CloudflareAccount struct{ ID, Name string }

type CloudflareZone struct{ ID, Name string }

// CloudflareStage is how far a deploy has got.
type CloudflareStage int

const (
	CloudflareChecking CloudflareStage = iota + 1
	CloudflareUploading
	CloudflareRouting
	CloudflareAnswering
)

// CloudflareTarget is where the Worker goes: into Account as Script, or
// the default name if empty; and, with Host, answering there too, in the
// zone whose id is Zone.
type CloudflareTarget struct{ Account, Script, Zone, Host string }

// CloudflareDeployment is a Worker that answers, at URL; Unreached if this
// Node did not reach it there, only on workers.dev.
type CloudflareDeployment struct {
	URL, Account, Script string
	Unreached            bool
}

// CloudflareWorker is the Worker as the account holds it: whether it is
// there, the build stamp it was deployed from, whether it is the one this
// Node carries, whether it serves the Networks asked, and whether it
// answers.
type CloudflareWorker struct {
	Exists, Current, Serving, Healthy bool
	Built                             int64
}

var (
	ErrCloudflareToken            = errors.New("app: Cloudflare does not accept the token")
	ErrCloudflarePermission       = errors.New("app: the Cloudflare token lacks a permission")
	ErrCloudflareNoAccount        = errors.New("app: the Cloudflare token reaches no account")
	ErrCloudflareUnhealthy        = errors.New("app: the relay Worker does not answer")
	ErrCloudflareHealthResponse   = fmt.Errorf("%w: unexpected response", ErrCloudflareUnhealthy)
	ErrCloudflareHealthDeployment = fmt.Errorf("%w: different deployment", ErrCloudflareUnhealthy)
	ErrCloudflareHost             = errors.New("app: Cloudflare would not put the relay Worker at the host")
	errCloudflareNewer            = errors.New("app: a newer build deployed the relay Worker")
	errRelayListFull              = errors.New("app: the relay list is full")
)

const (
	// workerChore is the election for checking and updating the Worker.
	workerChore = "relay-worker"
	// cloudflareChoreEvery is how often the elected Node checks the Worker.
	cloudflareChoreEvery = 5 * time.Minute
	// repairAfter is how many checks in a row must find the Worker silent,
	// this Node's own connection to it down too, before it is deployed
	// again to repair it: a deploy restarts every relay connection.
	repairAfter = 3
)

// cloudflareRun is this Node's deploy of the Worker. busy is set while a
// deploy, check or disconnect is under way, so that one runs at a time.
type cloudflareRun struct {
	mu      sync.Mutex
	busy    bool
	state   apppb.CloudflareState
	problem apppb.CloudflareProblem
	detail  string
	// stage is how far a deploy has got, and host where it puts the Worker.
	stage apppb.CloudflareStage
	host  string
	// stop ends the deploy under way, if any; cancelled is a cancel that
	// came before the deploy queued had begun.
	stop      context.CancelFunc
	cancelled bool
	jobs      chan cloudflareJob
	// poke has the Worker checked, as when the token changes.
	poke chan struct{}
	// file orders the reads and changes of the kept token.
	file sync.Mutex
	// silent counts the checks in a row that found the Worker down; only
	// the chore touches it.
	silent int
}

type cloudflareJob struct {
	token, account, script string
	// zone and host are where the Worker answers besides workers.dev.
	zone, host string
	// add is a device's connect: it puts the Worker on the list if it is
	// not there and keeps the token; a redeploy only updates the Worker.
	add bool
}

func (r *cloudflareRun) claim() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.busy {
		return false
	}
	r.busy = true
	return true
}

// settle ends what claim began, leaving state.
func (r *cloudflareRun) settle(state apppb.CloudflareState, problem apppb.CloudflareProblem) {
	r.settleWithDetail(state, problem, "")
}

func (r *cloudflareRun) settleWithDetail(state apppb.CloudflareState, problem apppb.CloudflareProblem, detail string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.detail = detail
	if state != apppb.CloudflareState_CLOUDFLARE_STATE_FAILED || r.state != apppb.CloudflareState_CLOUDFLARE_STATE_DEPLOYING {
		r.stage = 0
	}
	r.busy, r.state, r.problem = false, state, problem
}

// cancel stops the deploy under way, which then settles as idle, or
// clears the last one's failure.
func (r *cloudflareRun) cancel() {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.stop != nil:
		r.stop()
	case r.state == apppb.CloudflareState_CLOUDFLARE_STATE_DEPLOYING:
		r.cancelled = true
	case r.state == apppb.CloudflareState_CLOUDFLARE_STATE_FAILED || r.problem != 0:
		r.detail = ""
		r.state, r.problem, r.stage = apppb.CloudflareState_CLOUDFLARE_STATE_IDLE, 0, 0
	}
}

// running keeps stop as the way to end the deploy under way, or none;
// one cancelled before it began stops at once.
func (r *cloudflareRun) running(stop context.CancelFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stop = stop
	if stop != nil && r.cancelled {
		stop()
	}
	r.cancelled = false
}

// reached records how far the deploy has got.
func (r *cloudflareRun) reached(stage CloudflareStage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stage = apppb.CloudflareStage(stage)
}

func (r *cloudflareRun) release() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.busy = false
}

// fine ends what claim began with nothing to do, clearing a failure.
func (r *cloudflareRun) fine() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.busy = false
	if r.state == apppb.CloudflareState_CLOUDFLARE_STATE_FAILED {
		r.detail = ""
		r.state, r.problem, r.stage = apppb.CloudflareState_CLOUDFLARE_STATE_IDLE, 0, 0
	}
}

// deploying starts a deploy of the Worker to host, or workers.dev alone.
func (r *cloudflareRun) deploying(host string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state, r.problem = apppb.CloudflareState_CLOUDFLARE_STATE_DEPLOYING, apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_UNSPECIFIED
	r.detail = ""
	r.stage, r.host = apppb.CloudflareStage_CLOUDFLARE_STAGE_CHECKING, host
}

func (r *cloudflareRun) row() *apppb.CloudflareRelay {
	r.mu.Lock()
	defer r.mu.Unlock()
	row := &apppb.CloudflareRelay{State: r.state, Problem: r.problem, Stage: r.stage, HealthDetail: r.detail}
	if row.State == apppb.CloudflareState_CLOUDFLARE_STATE_UNSPECIFIED {
		row.State = apppb.CloudflareState_CLOUDFLARE_STATE_IDLE
	}
	if row.State == apppb.CloudflareState_CLOUDFLARE_STATE_DEPLOYING {
		row.Host = r.host
	}
	return row
}

func (a *App) cloudflareReady() bool {
	return a.Cloudflare != nil && a.CloudflareFile != "" && a.Nodes != nil && a.Relays != nil
}

func (a *App) heldCloudflare() cloudflareToken {
	a.cf.file.Lock()
	defer a.cf.file.Unlock()
	return loadCloudflareToken(a.CloudflareFile)
}

func (a *App) cloudflareRow() *apppb.CloudflareRelay {
	if !a.cloudflareReady() {
		return nil
	}
	row := a.cf.row()
	row.Available, row.TokenUrl = a.Cloudflare.Available(), a.Cloudflare.TokenURL()
	if held := a.heldCloudflare(); held.live() {
		row.Connected, row.Account, row.Script = true, held.Account, held.Script
		if row.State != apppb.CloudflareState_CLOUDFLARE_STATE_DEPLOYING {
			row.Host = held.Host
		}
	}
	return row
}

// cloudflareLoop deploys as devices ask, and checks the Worker at start,
// every few minutes and when the token changes.
func (a *App) cloudflareLoop(ctx context.Context) {
	if !a.cloudflareReady() {
		return
	}
	tick := time.NewTicker(cloudflareChoreEvery)
	defer tick.Stop()
	a.cloudflareChore(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-a.cf.jobs:
			a.deployCloudflare(ctx, job)
		case <-tick.C:
			a.cloudflareChore(ctx)
		case <-a.cf.poke:
			a.cloudflareChore(ctx)
		}
	}
}

// workerReady is what this Node holds to check and update the Worker: the
// version of the Network's token, if it holds one and carries the Worker.
func (a *App) workerReady() string {
	if a.Cloudflare == nil || !a.Cloudflare.Available() {
		return ""
	}
	held := a.heldCloudflare()
	if !held.live() {
		return ""
	}
	return strconv.FormatInt(held.ChangedMs, 10)
}

// cloudflareChore deploys the Worker again if this Node is elected and
// redeploys says so.
func (a *App) cloudflareChore(ctx context.Context) {
	held := a.heldCloudflare()
	if !held.live() || !a.leads(ctx, workerChore) || !a.cf.claim() {
		return
	}
	w, err := a.Cloudflare.Inspect(ctx, held.Token, held.Account, held.Script, a.workerNetworks(held.Account, held.Script))
	if err != nil {
		a.cloudflareFailed(cloudflareProblem(err))
		return
	}
	if w.Exists && !w.Healthy && !a.relayUp(held) {
		a.cf.silent++
	} else {
		a.cf.silent = 0
	}
	if !redeploys(a.Build, w, a.cf.silent >= repairAfter) {
		a.cf.fine()
		return
	}
	a.cf.silent = 0
	a.deployCloudflare(ctx, cloudflareJob{token: held.Token, account: held.Account, script: held.Script, zone: held.Zone, host: held.Host})
}

// relayUp tells whether this Node is connected to the Worker held's token
// deploys, as a relay of its list.
func (a *App) relayUp(held cloudflareToken) bool {
	info := a.Relays.RelaysInfo()
	for url, c := range info.Cloudflare {
		if c.Account != held.Account || c.Script != held.Script {
			continue
		}
		for _, s := range info.States {
			if s.URL == url && s.Connected {
				return true
			}
		}
	}
	return false
}

// redeploys tells whether a Node whose build stamp is built deploys over
// w: when it is gone, when the Node's build is newer and carries another
// Worker, when it serves other Networks than the list says, or, if
// repair, to repair one that does not answer. It never replaces a newer
// build's Worker, and a build without a stamp replaces none.
func redeploys(built int64, w CloudflareWorker, repair bool) bool {
	switch {
	case !w.Exists:
		return true
	case built == 0 || built < w.Built:
		return false
	case built > w.Built && !w.Current:
		return true
	case !w.Serving:
		return true
	}
	return repair
}

// deployCloudflare runs a claimed deploy to its end, or until a device
// cancels it.
func (a *App) deployCloudflare(parent context.Context, job cloudflareJob) {
	ctx, stop := context.WithCancel(parent)
	a.cf.running(stop)
	defer func() {
		a.cf.running(nil)
		stop()
	}()
	a.cf.deploying(job.host)
	// Only where a deploy got to is logged, never the token.
	slog.Info("relay Worker deploying", "account", job.account, "script", job.script, "host", job.host, "connect", job.add)
	if job.add {
		w, err := a.Cloudflare.Inspect(ctx, job.token, job.account, job.script, a.workerNetworks(job.account, job.script))
		if err == nil && w.Exists && w.Built > a.Build {
			err = errCloudflareNewer
		}
		if err != nil {
			a.deployEnded(ctx, parent, err)
			return
		}
	}
	// A redeploy follows the token: one disconnected or replaced since the
	// check deploys nothing, and a Worker deployed while it was being
	// disconnected is deleted again.
	if !job.add && !a.holdsToken(job) {
		a.cf.settle(apppb.CloudflareState_CLOUDFLARE_STATE_IDLE, 0)
		return
	}
	networks := a.workerNetworks(job.account, job.script)
	slog.Info("relay Worker uploading", "account", job.account, "networks", len(networks))
	d, err := a.Cloudflare.Deploy(ctx, job.token, CloudflareTarget{Account: job.account, Script: job.script, Zone: job.zone, Host: job.host}, networks, a.Build, a.cf.reached)
	if err != nil {
		a.deployEnded(ctx, parent, err)
		return
	}
	if !job.add && a.heldCloudflare().Removed {
		if err := a.Cloudflare.Remove(ctx, job.token, d.Account, d.Script); err != nil {
			a.cloudflareFailed(cloudflareProblem(err))
			return
		}
		a.cf.settle(apppb.CloudflareState_CLOUDFLARE_STATE_IDLE, 0)
		return
	}
	if job.add {
		if err := a.changeCloudflare(cloudflareToken{Token: job.token, Account: d.Account, Script: d.Script, Zone: job.zone, Host: job.host}); err != nil {
			a.cloudflareFailed(apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_FAILED)
			return
		}
	}
	host := RelayHost(d.URL)
	slog.Info("relay Worker answering", "host", host)
	source := CloudflareSource{Account: d.Account, Script: d.Script}
	_, err = a.editRelays(func(held SharedRelays) (SharedRelays, bool, error) { return withWorker(held, d.URL, source, job.add) })
	switch {
	case errors.Is(err, errRelayListFull):
		a.cloudflareFailed(apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_LIST_FULL)
	case err != nil && !errors.Is(err, ErrRelaysFixed):
		a.cloudflareFailed(apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_FAILED)
	default:
		slog.Info("relay Worker deployed", "host", host, "unreached", d.Unreached)
		var problem apppb.CloudflareProblem
		if d.Unreached {
			problem = apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_UNREACHED
		}
		a.cf.settle(apppb.CloudflareState_CLOUDFLARE_STATE_DONE, problem)
	}
}

// deployEnded settles a deploy that stopped at err: as idle if a device
// cancelled it (ctx ended while parent did not), else as failed.
func (a *App) deployEnded(ctx, parent context.Context, err error) {
	if ctx.Err() != nil && parent.Err() == nil {
		slog.Info("relay Worker deploy cancelled")
		a.cf.settle(apppb.CloudflareState_CLOUDFLARE_STATE_IDLE, 0)
		return
	}
	// A health check's failure says where and why, and holds no token.
	if errors.Is(err, ErrCloudflareUnhealthy) {
		slog.Warn("relay Worker does not answer", "err", RelayDiagnostic(err.Error()))
		type healthFailure interface {
			error
			HealthDetail() string
		}
		if failure, ok := errors.AsType[healthFailure](err); ok {
			a.cf.settleWithDetail(apppb.CloudflareState_CLOUDFLARE_STATE_FAILED, cloudflareProblem(err), failure.HealthDetail())
			return
		}
	}
	a.cloudflareFailed(cloudflareProblem(err))
}

// holdsToken tells whether job's token is still the Network's.
func (a *App) holdsToken(job cloudflareJob) bool {
	held := a.heldCloudflare()
	return held.live() && held.Token == job.token && held.Account == job.account && held.Script == job.script && held.Zone == job.zone && held.Host == job.host
}

// cloudflareFailed settles a deploy as failed. Only the problem is logged:
// the error may carry what Cloudflare echoed of the token.
func (a *App) cloudflareFailed(problem apppb.CloudflareProblem) {
	slog.Warn("relay Worker not deployed", "problem", problem.String())
	a.cf.settle(apppb.CloudflareState_CLOUDFLARE_STATE_FAILED, problem)
}

func cloudflareProblem(err error) apppb.CloudflareProblem {
	switch {
	case errors.Is(err, ErrCloudflareToken):
		return apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_TOKEN
	case errors.Is(err, ErrCloudflarePermission):
		return apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_PERMISSION
	case errors.Is(err, ErrCloudflareNoAccount):
		return apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_NO_ACCOUNT
	case errors.Is(err, ErrCloudflareHealthDeployment):
		return apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_HEALTH_DEPLOYMENT
	case errors.Is(err, ErrCloudflareHealthResponse):
		return apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_HEALTH_RESPONSE
	case errors.Is(err, ErrCloudflareUnhealthy):
		return apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_UNHEALTHY
	case errors.Is(err, errCloudflareNewer):
		return apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_NEWER
	case errors.Is(err, ErrCloudflareHost):
		return apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_HOST
	}
	return apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_FAILED
}

// withWorker puts the Worker at url in the list: in place of the Worker
// there before, as the source of the same URL added by hand, or, if add,
// at the end. The Network has one Worker, deployed with its one token: the
// other Networks the one before served, it serves too.
func withWorker(held SharedRelays, url string, source CloudflareSource, add bool) (SharedRelays, bool, error) {
	next := SharedRelays{URLs: slices.Clone(held.URLs), Cloudflare: maps.Clone(held.Cloudflare)}
	if next.Cloudflare == nil {
		next.Cloudflare = map[string]CloudflareSource{}
	}
	if i := slices.IndexFunc(next.URLs, func(u string) bool { _, ok := next.Cloudflare[u]; return ok }); i >= 0 {
		source.Networks = next.Cloudflare[next.URLs[i]].Networks
		delete(next.Cloudflare, next.URLs[i])
		next.URLs[i] = url
		seen := false
		next.URLs = slices.DeleteFunc(next.URLs, func(u string) bool {
			if u != url {
				return false
			}
			defer func() { seen = true }()
			return seen
		})
	} else if !slices.Contains(next.URLs, url) {
		if !add {
			return held, false, nil
		}
		if len(next.URLs) >= MaxRelays {
			return held, false, errRelayListFull
		}
		next.URLs = append(next.URLs, url)
	}
	next.Cloudflare[url] = source
	return next, !slices.Equal(next.URLs, held.URLs) || !maps.EqualFunc(next.Cloudflare, held.Cloudflare, CloudflareSource.equal), nil
}

// withoutWorkers drops the Workers from the list.
func withoutWorkers(held SharedRelays) (SharedRelays, bool) {
	next := SharedRelays{}
	for _, url := range held.URLs {
		if _, ok := held.Cloudflare[url]; !ok {
			next.URLs = append(next.URLs, url)
		}
	}
	return next, len(next.URLs) != len(held.URLs)
}

// hasWorker tells whether one of the list's relays is a Worker.
func hasWorker(held SharedRelays) bool {
	return len(held.Cloudflare) > 0
}
