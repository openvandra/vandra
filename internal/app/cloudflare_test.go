package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	testToken   = "synthetic-cloudflare-token-0123456789"
	testAccount = "0123456789abcdef0123456789abcdef"
	workerURL   = "wss://vandra-relay.example.workers.dev/"
)

// fakeDeployer stands for one Cloudflare account, holding one Worker. Its
// errors echo the token, as an API error might.
type fakeDeployer struct {
	mu       sync.Mutex
	accounts []CloudflareAccount
	zones    []CloudflareZone
	// zonesDenied is a token that may not list the account's zones.
	zonesDenied bool
	// misdirected is a resolver giving wrong answers for workers.dev.
	misdirected bool
	// hang is a deploy that waits for an answer until it is cancelled.
	hang bool
	// unreached is a Worker that runs but that this Node does not reach at
	// its host.
	unreached bool
	fail      error
	routeFail error
	worker    CloudflareWorker
	// served are the Networks the Worker serves; nil for any asked.
	served  []string
	deploys []string
	removed int
	// during runs inside a deploy, as something else happening meanwhile.
	during func()
}

func (f *fakeDeployer) Available() bool  { return true }
func (f *fakeDeployer) TokenURL() string { return "https://dash.example/tokens" }

func (f *fakeDeployer) echo(token string) error {
	if f.fail == nil {
		return nil
	}
	return fmt.Errorf("%w: refused Bearer %s", f.fail, token)
}

func (f *fakeDeployer) Accounts(_ context.Context, token string) ([]CloudflareAccount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.accounts), f.echo(token)
}

func (f *fakeDeployer) Zones(_ context.Context, token, _ string) ([]CloudflareZone, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.zonesDenied {
		return nil, ErrCloudflarePermission
	}
	return slices.Clone(f.zones), f.echo(token)
}

func (f *fakeDeployer) Deploy(ctx context.Context, token string, at CloudflareTarget, networks []string, built int64, progress func(CloudflareStage)) (CloudflareDeployment, error) {
	progress(CloudflareUploading)
	f.mu.Lock()
	hang := f.hang
	f.mu.Unlock()
	if hang {
		<-ctx.Done()
		return CloudflareDeployment{}, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.echo(token); err != nil {
		return CloudflareDeployment{}, err
	}
	progress(CloudflareRouting)
	if f.routeFail != nil {
		return CloudflareDeployment{}, f.routeFail
	}
	f.deploys = append(f.deploys, fmt.Sprintf("%s %s %d", at.Account, strings.Join(networks, ","), built))
	f.worker = CloudflareWorker{Exists: true, Current: true, Healthy: true, Built: built}
	f.served = slices.Clone(networks)
	if f.during != nil {
		f.during()
	}
	url := workerURL
	if at.Host != "" {
		url = "wss://" + at.Host + "/"
	}
	return CloudflareDeployment{URL: url, Account: at.Account, Script: orDefault(at.Script, "vandra-relay"), Unreached: f.unreached}, nil
}

func orDefault(s, otherwise string) string {
	if s == "" {
		return otherwise
	}
	return s
}

func (f *fakeDeployer) Inspect(_ context.Context, token, _, _ string, networks []string) (CloudflareWorker, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w := f.worker
	w.Serving = f.served == nil || slices.Equal(f.served, networks)
	return w, f.echo(token)
}

func (f *fakeDeployer) Remove(_ context.Context, token, _, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed++
	if err := f.echo(token); err != nil {
		return err
	}
	f.worker = CloudflareWorker{}
	return nil
}

func (f *fakeDeployer) WorkersDevMisdirected(context.Context) bool { return f.misdirected }

func (f *fakeDeployer) deployed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.deploys)
}

func (f *fakeDeployer) removals() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.removed
}

var device1 = keywire.Peer{Role: keywire.RoleMember, Key: keywire.Key{1}}

// cloudflareNode is a Node alone in its Network, deploying through fake.
func cloudflareNode(t *testing.T, r *testRelays, fake *fakeDeployer) *App {
	t.Helper()
	nodes := &testNodes{network: keywire.NetworkID{0xab, 0xcd}, self: keywire.NodeID{1}, down: true}
	a := &App{Relays: r, Nodes: nodes, Cloudflare: fake, CloudflareFile: filepath.Join(t.TempDir(), "cloudflare.json"), relaysChanged: make(chan struct{}, 1)}
	a.cf.jobs = make(chan cloudflareJob, 1)
	a.cf.poke = make(chan struct{}, 1)
	return a
}

func runCloudflare(t *testing.T, a *App) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.cloudflareLoop(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func keepToken(t *testing.T, a *App) {
	t.Helper()
	if err := a.changeCloudflare(cloudflareToken{Token: testToken, Account: testAccount, Script: "vandra-relay"}); err != nil {
		t.Fatal(err)
	}
}

func connect(a *App, peer keywire.Peer, token, account string) (*apppb.CloudflareConnect, error) {
	return connectAt(a, peer, &apppb.ConnectCloudflare{Token: token, Account: account, Placed: true})
}

// connectAt connects with m: its account, and where the Worker answers.
func connectAt(a *App, peer keywire.Peer, m *apppb.ConnectCloudflare) (*apppb.CloudflareConnect, error) {
	b, err := cloudflareConnector{a}.Query(context.Background(), peer, mustMarshal(m))
	if err != nil {
		return nil, err
	}
	out := &apppb.CloudflareConnect{}
	return out, proto.Unmarshal(b, out)
}

func disconnect(a *App, peer keywire.Peer, deleteWorker bool) ([]byte, error) {
	return cloudflareDisconnector{a}.Query(context.Background(), peer, mustMarshal(&apppb.DisconnectCloudflare{DeleteWorker: deleteWorker}))
}

func settled(t *testing.T, a *App, want apppb.CloudflareState) *apppb.CloudflareRelay {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if row := a.cloudflareRow(); row.State == want {
			return row
		}
		if time.Now().After(deadline) {
			t.Fatalf("state %v, want %v", a.cloudflareRow().State, want)
		}
	}
}

func TestTheTokenReachesEveryNodeAndADisconnectOnEitherRemovesIt(t *testing.T) {
	fake := &fakeDeployer{accounts: []CloudflareAccount{{ID: testAccount, Name: "Example"}}}
	one, two, oneNodes, _ := newNodeFixtures(t, func(a *App) {
		a.Relays = &testRelays{info: RelaysInfo{URLs: []string{"wss://a.example/"}}}
		a.Cloudflare, a.CloudflareFile = fake, filepath.Join(t.TempDir(), "cloudflare.json")
	})
	if _, err := connect(one.app, device1, testToken, ""); err != nil {
		t.Fatal(err)
	}
	settled(t, one.app, apppb.CloudflareState_CLOUDFLARE_STATE_DONE)
	if got := fake.deployed(); len(got) != 1 || got[0] != testAccount+" "+hex.EncodeToString(oneNodes.network[:])+" 0" {
		t.Fatalf("deployed %v", got)
	}
	two.eventually("two takes the token", func() bool { return two.app.cloudflareRow().Connected })
	// Both now stand for the Worker's chore, ready with the same token.
	if r1, r2 := one.app.workerReady(), two.app.workerReady(); r1 == "" || r1 != r2 {
		t.Fatalf("ready %q and %q", r1, r2)
	}
	for _, f := range []*fixture{one, two} {
		if info, err := os.Stat(f.app.CloudflareFile); err != nil || !privateMode(info.Mode()) {
			t.Fatalf("token file %v, %v", info, err)
		}
	}
	want := CloudflareSource{Account: testAccount, Script: "vandra-relay"}
	two.eventually("two takes the Worker", func() bool { return two.relays().RelaysInfo().Cloudflare[workerURL].equal(want) })
	if got := two.relays().urls(); !slices.Equal(got, []string{"wss://a.example/", workerURL}) {
		t.Fatalf("two holds %v", got)
	}
	// Either Node disconnects it, deleting the Worker, and the other forgets it.
	before := one.app.heldCloudflare()
	if _, err := disconnect(two.app, device1, true); err != nil {
		t.Fatal(err)
	}
	if fake.removals() != 1 {
		t.Fatal("the Worker was not deleted")
	}
	one.eventually("one forgets the token", func() bool { return !one.app.cloudflareRow().Connected })
	if one.app.workerReady() != "" {
		t.Fatal("one stands for the Worker without a token")
	}
	one.eventually("one drops the Worker", func() bool { return slices.Equal(one.relays().urls(), []string{"wss://a.example/"}) })
	// Asked again, and offered the older copy: the removal stands.
	one.app.pullAllCloudflare(one.ctx)
	two.app.pullAllCloudflare(two.ctx)
	for _, f := range []*fixture{one, two} {
		if err := f.app.takeCloudflare(before); err != nil {
			t.Fatal(err)
		}
		if held := f.app.heldCloudflare(); !held.Removed || held.Token != "" {
			t.Fatalf("a removed token came back: %+v", held.Removed)
		}
		if b, err := os.ReadFile(f.app.CloudflareFile); err != nil || bytes.Contains(b, []byte(testToken)) {
			t.Fatal("the token stayed on disk", err)
		}
	}
	_, err := disconnect(one.app, device1, false)
	refusedAs(t, "unavailable", err)
}

func TestAnOlderBuildNeverReplacesTheWorker(t *testing.T) {
	newer := CloudflareWorker{Exists: true, Healthy: true, Built: 200}
	for _, tc := range []struct {
		name   string
		built  int64
		worker CloudflareWorker
		deploy bool
	}{
		{"older over newer", 100, newer, false},
		{"older over a newer broken one", 100, CloudflareWorker{Exists: true, Built: 200}, false},
		{"newer over older", 300, newer, true},
		{"newer carrying the same Worker", 300, CloudflareWorker{Exists: true, Current: true, Healthy: true, Built: 200}, false},
		{"unstamped over unstamped", 0, CloudflareWorker{Exists: true, Healthy: true}, false},
		{"unstamped repairing", 0, CloudflareWorker{Exists: true}, false},
		{"same build repairing", 200, CloudflareWorker{Exists: true, Current: true, Built: 200}, true},
		{"unstamped where none is", 0, CloudflareWorker{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeDeployer{worker: tc.worker}
			a := cloudflareNode(t, &testRelays{}, fake)
			a.Build = tc.built
			keepToken(t, a)
			// Enough checks to repair a Worker that stays silent.
			for range repairAfter {
				a.cloudflareChore(context.Background())
			}
			got := fake.deployed()
			if !tc.deploy && len(got) != 0 || tc.deploy && (len(got) != 1 || !strings.HasSuffix(got[0], fmt.Sprintf(" %d", tc.built))) {
				t.Fatalf("deployed %v", got)
			}
		})
	}
}

func TestASilentWorkerIsRepairedOnlyAfterChecksInARowAndWithItsRelayDown(t *testing.T) {
	silent := CloudflareWorker{Exists: true, Current: true, Built: 100}
	r := &testRelays{info: RelaysInfo{URLs: []string{workerURL}, Cloudflare: map[string]CloudflareSource{workerURL: {Account: testAccount, Script: "vandra-relay"}},
		States: []keywire.RelayState{{URL: workerURL, Connected: true}}}}
	fake := &fakeDeployer{worker: silent}
	a := cloudflareNode(t, r, fake)
	a.Build = 100
	keepToken(t, a)
	ctx := context.Background()
	// This Node still reaches it as a relay: the health check is not believed.
	for range repairAfter + 1 {
		a.cloudflareChore(ctx)
	}
	if got := fake.deployed(); len(got) != 0 {
		t.Fatalf("repaired a Worker this Node is connected to: %v", got)
	}
	r.mu.Lock()
	r.info.States[0].Connected = false
	r.mu.Unlock()
	// A check that finds it answering starts the count again.
	for _, healthy := range []bool{false, false, true, false, false} {
		fake.mu.Lock()
		fake.worker.Healthy = healthy
		fake.mu.Unlock()
		a.cloudflareChore(ctx)
	}
	if got := fake.deployed(); len(got) != 0 {
		t.Fatalf("repaired before %d silent checks in a row: %v", repairAfter, got)
	}
	a.cloudflareChore(ctx)
	if got := fake.deployed(); len(got) != 1 {
		t.Fatalf("not repaired after %d silent checks: %v", repairAfter, got)
	}
}

func TestADisconnectDuringARedeployLeavesNoWorker(t *testing.T) {
	ctx := context.Background()
	fake := &fakeDeployer{worker: CloudflareWorker{Exists: true, Healthy: true, Built: 100}}
	r := &testRelays{}
	a := cloudflareNode(t, r, fake)
	a.Build = 200
	keepToken(t, a)
	job := cloudflareJob{token: testToken, account: testAccount, script: "vandra-relay"}

	// Disconnected after the check, before the upload: nothing is deployed.
	if err := a.changeCloudflare(cloudflareToken{Removed: true}); err != nil {
		t.Fatal(err)
	}
	a.deployCloudflare(ctx, job)
	if got := fake.deployed(); len(got) != 0 {
		t.Fatalf("deployed a disconnected token's Worker: %v", got)
	}

	// Disconnected while uploading: the Worker just made is deleted.
	keepToken(t, a)
	fake.during = func() { _ = a.takeCloudflare(cloudflareToken{Removed: true, ChangedMs: time.Now().UnixMilli() + 1000}) }
	a.deployCloudflare(ctx, job)
	if len(fake.deployed()) != 1 || fake.removals() != 1 || fake.worker.Exists || len(r.urls()) != 0 {
		t.Fatalf("after a disconnect during the upload: deployed %v, removed %d, Worker %+v, list %v", fake.deployed(), fake.removals(), fake.worker, r.urls())
	}
}

func TestAnOlderNodesConnectLeavesANewerWorker(t *testing.T) {
	fake := &fakeDeployer{worker: CloudflareWorker{Exists: true, Healthy: true, Built: 200}}
	r := &testRelays{}
	a := cloudflareNode(t, r, fake)
	a.Build = 100
	runCloudflare(t, a)
	if _, err := connect(a, device1, testToken, testAccount); err != nil {
		t.Fatal(err)
	}
	if row := settled(t, a, apppb.CloudflareState_CLOUDFLARE_STATE_FAILED); row.Problem != apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_NEWER || row.Connected {
		t.Fatalf("row %v", row)
	}
	if len(fake.deployed()) != 0 || len(r.urls()) != 0 {
		t.Fatal("an older build replaced the Worker")
	}
	// A newer one does.
	a.Build = 300
	if _, err := connect(a, device1, testToken, testAccount); err != nil {
		t.Fatal(err)
	}
	settled(t, a, apppb.CloudflareState_CLOUDFLARE_STATE_DONE)
	if got := fake.deployed(); len(got) != 1 || !a.cloudflareRow().Connected {
		t.Fatalf("deployed %v", got)
	}
}

func TestARevokedTokenShowsAndNeverLeaks(t *testing.T) {
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	fake := &fakeDeployer{fail: ErrCloudflareToken}
	r := &testRelays{}
	a := cloudflareNode(t, r, fake)
	keepToken(t, a)
	runCloudflare(t, a)
	if row := settled(t, a, apppb.CloudflareState_CLOUDFLARE_STATE_FAILED); row.Problem != apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_TOKEN || !row.Connected {
		t.Fatalf("row %v", row)
	}
	var seen [][]byte
	answer, err := connect(a, device1, testToken+"-new", "")
	if err != nil {
		t.Fatal(err)
	}
	seen = append(seen, mustMarshal(answer))
	_, err = disconnect(a, device1, true)
	refusedAs(t, "unavailable", err)
	seen = append(seen, []byte(err.Error()))
	b, err := relayQuery{a: a}.Query(context.Background(), device1, nil)
	if err != nil {
		t.Fatal(err)
	}
	seen = append(seen, b, logs.Bytes())
	for _, s := range seen {
		if bytes.Contains(s, []byte(testToken)) {
			t.Fatalf("the token got out: %q", s)
		}
	}
	if len(r.urls()) != 0 || len(fake.deployed()) != 0 {
		t.Fatal("a refused token changed something")
	}
}

func TestConnectRefusalsDeployNothing(t *testing.T) {
	full := &testRelays{info: RelaysInfo{URLs: make([]string, MaxRelays)}}
	fake := &fakeDeployer{}
	a := cloudflareNode(t, full, fake)
	runCloudflare(t, a)
	_, err := connect(a, device1, testToken, testAccount)
	refusedAs(t, "invalid", err)

	fake.accounts = []CloudflareAccount{{ID: testAccount, Name: "One"}, {ID: strings.Repeat("ab", 16), Name: "Two"}}
	full.info.URLs = nil
	answer, err := connect(a, device1, testToken, "")
	if err != nil || len(answer.Accounts) != 2 {
		t.Fatalf("choice %v, %v", answer, err)
	}
	if _, err := os.Stat(a.CloudflareFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("kept the token before deploying")
	}
	if len(fake.deployed()) != 0 {
		t.Fatal("deployed before an account was chosen")
	}
	// The choice made, it deploys.
	if _, err := connect(a, device1, testToken, testAccount); err != nil {
		t.Fatal(err)
	}
	settled(t, a, apppb.CloudflareState_CLOUDFLARE_STATE_DONE)
	if got := full.urls(); !slices.Equal(got, []string{workerURL}) {
		t.Fatalf("list %v", got)
	}
}

func TestOnlyDevicesConnectCloudflare(t *testing.T) {
	// Over the wire, another Node of the Network is refused.
	one, _, oneNodes, _ := newNodeFixtures(t)
	cl, err := oneNodes.Client(one.ctx, oneNodes.other.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{connectCloudflareQuery, disconnectCloudflareQuery, cancelCloudflareQuery} {
		if _, err := cl.Query(one.ctx, query, nil); err == nil {
			t.Fatalf("a Node asked %s", query)
		}
	}
}

func refusedAs(t *testing.T, code string, err error) {
	t.Helper()
	if r := (*state.Rejection)(nil); !errors.As(err, &r) || r.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}

type failedProbe struct{ error }

func (failedProbe) HealthDetail() string { return "https://relay.example.invalid/healthz: timeout" }
func (e failedProbe) Unwrap() error      { return e.error }

func TestCloudflareHealthDetailEndsWithTheFailure(t *testing.T) {
	a := cloudflareNode(t, &testRelays{}, &fakeDeployer{})
	a.cf.deploying("")
	probe := failedProbe{fmt.Errorf("%w: private detail", ErrCloudflareUnhealthy)}
	a.deployEnded(t.Context(), t.Context(), probe)
	if row := a.cloudflareRow(); row.HealthDetail != probe.HealthDetail() || row.Problem != apppb.CloudflareProblem_CLOUDFLARE_PROBLEM_UNHEALTHY {
		t.Fatalf("row: %v", row)
	}
	a.cf.deploying("")
	if row := a.cloudflareRow(); row.HealthDetail != "" {
		t.Fatalf("stale detail: %v", row)
	}
}

func TestWorkerLogsOnlyTheRelayHost(t *testing.T) {
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	a := cloudflareNode(t, &testRelays{}, &fakeDeployer{})
	a.deployCloudflare(t.Context(), cloudflareJob{add: true, token: testToken, account: testAccount, script: "vandra-relay"})
	a.deployEnded(t.Context(), t.Context(), fmt.Errorf("%w: Get %q: timeout", ErrCloudflareUnhealthy, "https://relay.example.test/private"))
	if !strings.Contains(logs.String(), "vandra-relay.example.workers.dev") || strings.Contains(logs.String(), "://") || strings.Contains(logs.String(), "private") {
		t.Fatalf("Worker logs: %s", logs.String())
	}
}
