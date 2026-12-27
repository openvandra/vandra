package agentplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestSteeringWireRefusalAndRedaction(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want error
	}{
		{app.ErrNoTurn, app.ErrNoTurn},
		{fmt.Errorf("diagnostic: %w", app.ErrNoTurn), app.ErrSteerUnconfirmed},
		{errors.New("diagnostic"), app.ErrSteerUnconfirmed},
	} {
		e := toWire(steeringReply(tc.err))
		if strings.Contains(e.Message, "diagnostic") {
			t.Fatal("steering diagnostic sent to the Node")
		}
		if tc.want == app.ErrSteerUnconfirmed {
			// Also exercise an older peer that sent the diagnostic verbatim.
			e = toWire(tc.err)
		}
		if err := steeringFromWire(e); err != tc.want {
			t.Fatalf("steering error = %v, want %v", err, tc.want)
		}
	}
}

// The test binary, run with this set, is the plugin.
const asPlugin = "AGENTPLUGIN_TEST_PLUGIN"

func TestMain(m *testing.M) {
	switch os.Getenv(asPlugin) {
	case "":
	case "slow-reader", "blocked-reader", "drip-reader":
		os.Exit(servePausedReader())
	case "stuck":
		var init message
		if json.NewDecoder(os.Stdin).Decode(&init) != nil {
			os.Exit(1)
		}
		newConn(os.Stdin, os.Stdout, nil).reply(*init.ID, &apppb.PluginInfo{Protocol: Protocol}, nil)
		time.Sleep(time.Minute)
		os.Exit(1)
	case "listening":
		os.Exit(serveListening())
	case "lying":
		os.Exit(serveLying())
	case "output-first":
		os.Exit(serveOutputFirst())
	case "receipts-only":
		os.Exit(serveReceiptsOnly())
	default:
		err := Serve(func(_ context.Context, init Init) (app.Agent, error) {
			dir := init.Dir
			if dir == "" {
				return nil, errors.New("no directory")
			}
			switch os.Getenv(asPlugin) {
			case "bridge-instructions":
				return instructionAgent{testAgent{dir: dir}}, nil
			case "agent-accounts":
				return accountsPluginAgent{testAgent: testAgent{dir: dir}, supported: true}, nil
			case "agent-accounts-off":
				return accountsPluginAgent{testAgent: testAgent{dir: dir}, supported: false}, nil
			case "catalog":
				return catalogAgent{testAgent{dir: dir}}, nil
			case "planning":
				return planAgent{testAgent{dir: dir}, init.Version}, nil
			case "compacting":
				return compactingAgent{readingAgent{testAgent{dir: dir}}}, nil
			case "handoff":
				return handoffPluginAgent{testAgent{dir: dir}}, nil
			case "reading":
				return readingAgent{testAgent{dir: dir}}, nil
			case "receipting":
				return receiptAgent{testAgent{dir: dir}}, nil
			case "linewise":
				return linewiseAgent{readingAgent{testAgent{dir: dir}}}, nil
			case "restricted":
				return restrictedAgent{testAgent{dir: dir}}, nil
			case "signing":
				return signingAgent{testAgent{dir: dir}}, nil
			case "program":
				cmd, err := init.Command("agent")
				if err != nil {
					return nil, err
				}
				return programAgent{testAgent{dir: dir}, cmd}, nil
			}
			return &testAgent{dir: dir, tasked: new(atomic.Pointer[func(string) (bool, bool)])}, nil
		}, os.Stdin, os.Stdout)
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// testAgent does in a turn what its prompt says. It keeps a dir, where it
// records across the process boundary what the Node cannot see directly:
// that it detached rather than closed, and what it was told of a session's
// background tasks while pruning.
type testAgent struct {
	dir    string
	tasked *atomic.Pointer[func(id string) (bool, bool)]
}

type catalogAgent struct{ testAgent }

// planAgent reads its plan, a window labelled with the version it was told.
type planAgent struct {
	testAgent
	version string
}

func (a planAgent) PlanLimits(_ context.Context, afterTurn bool) ([]*apppb.LimitWindow, error) {
	if a.version == "waiting" {
		return nil, &app.PlanLater{After: 30 * time.Second}
	}
	return []*apppb.LimitWindow{{Id: "w", Label: a.version, Group: fmt.Sprint(afterTurn)}}, nil
}

func (catalogAgent) Models(context.Context) ([]*apppb.Model, error) {
	return []*apppb.Model{{Id: "opaque/model/id"}}, nil
}

func (catalogAgent) ModelCatalog(context.Context) (*apppb.PluginModels, error) {
	return &apppb.PluginModels{
		Models: []*apppb.Model{{Id: "opaque/model/id"}},
		OwnProviders: []*apppb.AgentOwnProvider{{
			Id: "provider/opaque", Name: "Provider, label", Models: []string{"opaque/model/id"},
		}},
	}, nil
}

func (testAgent) Turn(ctx context.Context, s app.SessionRef, p app.Prompt, out app.Output) error {
	switch p.Text {
	case "reject":
		return app.ErrBeforeNoBalance
	case "late":
		out.Submitted()
		return app.ErrBeforeNoBalance
	case "bridged":
		if s.Provider == nil || !s.Provider.Bridged {
			return errors.New("plugin would send telemetry for a bridged turn")
		}
		return nil
	case "work":
		if err := out.Bind("native-" + s.ID); err != nil {
			return err
		}
		if err := out.Live(app.Live{Item: &apppb.Item{Id: "i1"}}); err != nil {
			return err
		}
		got, err := out.Ask(ctx, &apppb.Request{Id: "r1"})
		if err != nil {
			return err
		}
		said, err := out.Call(app.WithCall(ctx, "call-1"), s.Tools[0].Name, json.RawMessage(`{"q":"`+got.Option+`"}`))
		if err != nil {
			return err
		}
		return out.Live(app.Live{Item: &apppb.Item{Id: said}})
	case "hang":
		<-ctx.Done()
		return context.Cause(ctx)
	case "undeclared-receipt":
		return out.(app.ReceiptRecorder).Receipt(goodReceipt)
	case "die":
		os.Exit(3)
	}
	return nil
}

func (testAgent) Transcript(s app.SessionRef) app.Transcript {
	return app.Transcript{Path: "/t/" + s.Native}
}

func (testAgent) Project(line []byte) ([]*apppb.Item, error) {
	return []*apppb.Item{{Id: string(line)}}, nil
}

func (testAgent) History(context.Context, int) ([]app.Past, error) { return nil, nil }

func (testAgent) Permissions() []*apppb.PermissionLevel {
	return []*apppb.PermissionLevel{{Id: "default"}}
}

func (testAgent) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	return nil, nil, app.ErrSignedOut
}

func (testAgent) Reattach(_ context.Context, s app.SessionRef, out app.Output) error {
	if s.Native == "gone" {
		return app.ErrNoTurn
	}
	return out.Live(app.Live{Item: &apppb.Item{Id: "again-" + s.Native + s.NativeTurn}})
}

func (testAgent) SubagentModel(_ context.Context, _ app.SessionRef, call string) (string, error) {
	if call == "huge" {
		return strings.Repeat("x", 257), nil
	}
	return "child-model", nil
}

func (testAgent) SubagentState(context.Context, app.SessionRef, string) (apppb.SubagentState, error) {
	return apppb.SubagentState_SUBAGENT_STATE_STOPPED, nil
}

func (testAgent) Subagent(_ context.Context, _ app.SessionRef, call string) ([]*apppb.Item, bool, error) {
	switch call {
	case "none":
		return nil, false, nil
	case "huge":
		return []*apppb.Item{{Id: strings.Repeat("x", maxLine)}}, true, nil
	}
	return []*apppb.Item{{Id: "sub-" + call}}, true, nil
}

func (testAgent) Serve(_ context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	who := caller.Node + ":" + caller.Session
	if p != nil {
		who += "/" + p.ID
	}
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Model{Model: turn.GetModel()}}); err != nil {
		return err
	}
	if err := caller.Limits(context.Background(), []*apppb.LimitWindow{{Id: "five_hour"}}); err != nil {
		return err
	}
	return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: "served " + who}})
}

func (testAgent) Release(context.Context, string, bool) error { return nil }

func (testAgent) SetPermission(_ context.Context, s app.SessionRef) error {
	if s.Permission == "bad" {
		return errors.New("no such level")
	}
	return nil
}

func (testAgent) Installed() string { return "claude-1.2.3" }

func (testAgent) Elsewhere(context.Context) ([]app.Outside, error) {
	return []app.Outside{{Native: "n1", Busy: true, Terminal: true}}, nil
}

func (testAgent) TakeOver(_ context.Context, native string) error {
	if native == "none" {
		return app.ErrNoTurn
	}
	return nil
}

func (testAgent) Live(context.Context) (map[string]time.Time, error) {
	return map[string]time.Time{"n1": time.UnixMilli(1000)}, nil
}

func (testAgent) CommandOutput(context.Context, app.SessionRef, string, int64, int) (app.Printed, bool, error) {
	return app.Printed{}, false, nil
}

func (testAgent) StopCommand(_ context.Context, s app.SessionRef, task, run string) error {
	if s.ID != "s1" || s.Native != "n1" || task != "web" || run != "active" {
		return errors.New("wrong command run")
	}
	return nil
}

func (testAgent) CommandPorts(_ context.Context, s app.SessionRef, tasks []string) ([]*apppb.CommandPort, error) {
	if s.ID != "s1" || s.Native != "n1" || len(tasks) != 1 || tasks[0] != "web" {
		return nil, errors.New("wrong command")
	}
	return []*apppb.CommandPort{{Task: tasks[0], Port: 8080}}, nil
}

func (testAgent) Processes(context.Context) (map[string]app.Process, error) {
	return map[string]app.Process{"s1": {Pid: 4242, Provider: "", ProviderKnown: true, Carries: true}, "s2": {Pid: 4343, Tasks: true, Wakes: "cron 17 3 * * *",
		Wakeups: []*apppb.ScheduledWakeup{{Kind: apppb.WakeupKind_WAKEUP_KIND_SELF, DueMs: 7}}, MoreWakeups: 2, WakeupsStale: true}, "s3": {Pid: 4444, Idle: true}}, nil
}

func (testAgent) Forks() {}

func (testAgent) PrepareRewind(s app.SessionRef) error {
	if s.Native != "n1" || s.Rewinds != 3 {
		return errors.New("conversation still carries work")
	}
	return nil
}

func (testAgent) CheckFork(s app.SessionRef) error {
	if s.ForkFrom != "n1" || s.ForkAt != "r1" {
		return fmt.Errorf("%w: compacted since", app.ErrForkPoint)
	}
	return nil
}

func (testAgent) StopForArchive(_ context.Context, session app.SessionRef) error {
	if session.ID == "scheduled" {
		return app.ErrWakesUnknown
	}
	if session.ID == "durable" {
		return app.ErrWakesDurable
	}
	if session.ID != "resting" {
		return errors.New("process has work")
	}
	return nil
}

func (testAgent) CheckWakes(_ context.Context, session app.SessionRef) error {
	if session.ID == "scheduled" {
		return app.ErrWakesUnknown
	}
	return nil
}

func (testAgent) StopSession(_ context.Context, s app.SessionRef) error {
	if s.ID != "s1" {
		return errors.New("no process for " + s.ID)
	}
	return nil
}

func (testAgent) StartSession(_ context.Context, s app.SessionRef) error {
	if s.Native == "" || len(s.Tools) != 1 {
		return errors.New("start without its conversation or tools")
	}
	return nil
}

func (testAgent) Awake(s app.SessionRef) bool { return s.Native == "yes" }

func (testAgent) Dormant(_ context.Context, s app.SessionRef) bool { return s.Native == "gone" }

func (testAgent) FollowWoken(_ context.Context, s app.SessionRef, out app.Output) error {
	if s.Native == "none" {
		return app.ErrNoTurn
	}
	return out.Live(app.Live{Item: &apppb.Item{Id: "followed-" + s.Native}})
}

func (testAgent) Woken(woke func(id string)) {
	if woke != nil {
		woke("woken-1")
	}
}

func (testAgent) Held(_ context.Context, s app.SessionRef) (bool, error) {
	return s.Model == "carried", nil
}

func (testAgent) Settles(settled func(id string)) {
	if settled != nil {
		settled("settled-1")
	}
}

// nodeTasks is a Node's answer of which sessions have background tasks:
// "busy" has, "unread" is not known yet.
func nodeTasks(id string) (bool, bool) { return id == "busy", id != "unread" }

// PruneAround asks the Node about two sessions and records what it was
// told, since the Node cannot see the reverse call return.
func (t testAgent) PruneAround(tasked func(id string) (bool, bool)) {
	if t.tasked != nil {
		t.tasked.Store(&tasked)
	}
	answer := func(id string) string {
		yes, known := tasked(id)
		return fmt.Sprintf("%s=%t/%t", id, yes, known)
	}
	line := answer("busy") + " " + answer("idle") + " " + answer("unread")
	_ = os.WriteFile(filepath.Join(t.dir, "tasked"), []byte(line), 0o600)
}

// PrepareDetach records what it was told of a session's background tasks
// as the Node detaches.
func (t testAgent) PrepareDetach() {
	if t.tasked == nil {
		return
	}
	if tasked := t.tasked.Load(); tasked != nil {
		yes, known := (*tasked)("busy")
		_ = os.WriteFile(filepath.Join(t.dir, "handover"), []byte(fmt.Sprintf("busy=%t/%t", yes, known)), 0o600)
	}
}

func (t testAgent) Detach() {
	_ = os.WriteFile(filepath.Join(t.dir, "stopped"), []byte("detach"), 0o600)
}

func (t testAgent) Close() { _ = os.WriteFile(filepath.Join(t.dir, "stopped"), []byte("close"), 0o600) }

// output is what the Node's side records of a turn.
type recorded struct {
	app.Output
	submitted bool
	mu        sync.Mutex
	native    string
	live      []string
	call      string
}

func (o *recorded) Bind(native string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.native = native
	return nil
}

func (o *recorded) Live(l app.Live) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.live = append(o.live, l.Item.GetId())
	return nil
}

func (o *recorded) Ask(context.Context, *apppb.Request) (app.Answer, error) {
	return app.Answer{Option: "yes"}, nil
}

func (o *recorded) Call(ctx context.Context, tool string, args json.RawMessage) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.call = app.CallOf(ctx) + " " + tool + " " + string(args)
	return "done", nil
}

func (o *recorded) Alive() {}

func start(t *testing.T) *Plugin {
	t.Helper()
	return startAs(t, "1")
}

// startAs starts the test binary as the plugin kind names.
func startAs(t *testing.T, kind string) *Plugin {
	t.Helper()
	t.Setenv(asPlugin, kind)
	p, err := Start(t.Context(), "test", []string{os.Args[0]}, Init{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestPoolSubmissionAcrossPlugin(t *testing.T) {
	p := start(t)
	for _, prompt := range []string{"reject", "late"} {
		out := &recorded{}
		err := p.Turn(t.Context(), app.SessionRef{ID: "s1"}, app.Prompt{Text: prompt}, out)
		if err == nil || app.RejectedBeforeExecution(err) != (prompt == "reject") || out.submitted != (prompt == "late") {
			t.Fatalf("%s: error %v, submitted %v", prompt, err, out.submitted)
		}
	}
}

func TestATurnRunsThroughThePlugin(t *testing.T) {
	p := start(t)
	out := &recorded{}
	s := app.SessionRef{ID: "s1", Tools: []app.Tool{{Name: "look", Schema: json.RawMessage(`{"type":"object"}`)}}}
	if err := p.Turn(t.Context(), s, app.Prompt{Text: "work"}, out); err != nil {
		t.Fatal(err)
	}
	if out.native != "native-s1" || strings.Join(out.live, ",") != "i1,done" || out.call != `call-1 look {"q":"yes"}` {
		t.Fatalf("the Node saw %q %v %q", out.native, out.live, out.call)
	}
	if got := p.Transcript(app.SessionRef{Native: "n"}); got.Path != "/t/n" {
		t.Fatalf("transcript %v", got)
	}
	if items, err := p.Project([]byte("line")); err != nil || items[0].GetId() != "line" {
		t.Fatalf("project %v %v", items, err)
	}
}

func TestAPluginHasOnlyWhatItDeclares(t *testing.T) {
	p := start(t)
	if !p.Declares(reflect.TypeFor[app.Accounted]()) {
		t.Fatal("its account not declared")
	}
	for _, c := range []reflect.Type{reflect.TypeFor[app.Steerer](), reflect.TypeFor[app.Compactor](), reflect.TypeFor[app.Metered](), reflect.TypeFor[app.ContextWindowResolver](), reflect.TypeFor[app.Resumable]()} {
		if p.Declares(c) {
			t.Fatalf("%v declared", c)
		}
	}
	if _, _, err := p.Account(t.Context()); !errors.Is(err, app.ErrSignedOut) {
		t.Fatalf("account: %v", err)
	}
}

func TestOwnProviderCatalogRequiresDeclaredCapability(t *testing.T) {
	plain := start(t)
	if plain.Declares(reflect.TypeFor[app.ModelCataloger]()) {
		t.Fatal("undeclared provider catalog capability")
	}
	catalog := startAs(t, "catalog")
	if !catalog.Declares(reflect.TypeFor[app.ModelCataloger]()) {
		t.Fatal("provider catalog capability missing")
	}
	got, err := catalog.ModelCatalog(t.Context())
	if err != nil || len(got.GetOwnProviders()) != 1 || got.GetOwnProviders()[0].GetId() != "provider/opaque" {
		t.Fatalf("catalog %v, %v", got, err)
	}
}

func TestPlanLimitsRunThroughAPluginThatDeclaresThem(t *testing.T) {
	if start(t).Declares(reflect.TypeFor[app.PlanReader]()) {
		t.Fatal("undeclared plan reading")
	}
	t.Setenv(asPlugin, "planning")
	p, err := Start(t.Context(), "test", []string{os.Args[0]}, Init{Dir: t.TempDir(), Version: "1.5.25"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if !p.Declares(reflect.TypeFor[app.PlanReader]()) {
		t.Fatal("plan reading not declared")
	}
	got, err := p.PlanLimits(t.Context(), true)
	if err != nil || len(got) != 1 || got[0].GetLabel() != "1.5.25" || got[0].GetGroup() != "true" {
		t.Fatalf("plan %v, %v", got, err)
	}
	waiting, err := Start(t.Context(), "test", []string{os.Args[0]}, Init{Dir: t.TempDir(), Version: "waiting"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(waiting.Close)
	var later *app.PlanLater
	if _, err := waiting.PlanLimits(t.Context(), true); !errors.As(err, &later) || later.After != 30*time.Second {
		t.Fatalf("plan delay: %v", err)
	}
}

func TestReattachSubagentAndServeRunThroughThePlugin(t *testing.T) {
	p := start(t)
	for _, c := range []reflect.Type{
		reflect.TypeFor[app.Reattacher](), reflect.TypeFor[app.Delegating](), reflect.TypeFor[app.SubagentTracking](), reflect.TypeFor[app.SubagentModeling](), reflect.TypeFor[app.Engine](),
	} {
		if !p.Declares(c) {
			t.Fatalf("%v not declared", c)
		}
	}

	if state, err := p.SubagentState(t.Context(), app.SessionRef{ID: "s"}, "c1"); err != nil || state != apppb.SubagentState_SUBAGENT_STATE_STOPPED {
		t.Fatalf("subagent state: %v, %v", state, err)
	}
	if model, err := p.SubagentModel(t.Context(), app.SessionRef{ID: "s"}, "c1"); err != nil || model != "child-model" {
		t.Fatalf("subagent model %q: %v", model, err)
	}
	if _, err := p.SubagentModel(t.Context(), app.SessionRef{ID: "s"}, "huge"); err == nil {
		t.Fatal("accepted oversized subagent model")
	}
	items, ok, err := p.Subagent(t.Context(), app.SessionRef{ID: "s"}, "c1")
	if err != nil || !ok || len(items) != 1 || items[0].GetId() != "sub-c1" {
		t.Fatalf("subagent: %v %v %v", items, ok, err)
	}
	if _, ok, err := p.Subagent(t.Context(), app.SessionRef{ID: "s"}, "none"); ok || err != nil {
		t.Fatalf("subagent none: %v %v", ok, err)
	}

	out := &recorded{}
	if err := p.Reattach(t.Context(), app.SessionRef{Native: "n"}, out); err != nil {
		t.Fatalf("reattach: %v", err)
	}
	if strings.Join(out.live, ",") != "again-n" {
		t.Fatalf("reattach reported %v", out.live)
	}
	if err := p.Reattach(t.Context(), app.SessionRef{Native: "gone"}, &recorded{}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("reattach gone: %v", err)
	}

	var got []string
	limits := func(_ context.Context, windows []*apppb.LimitWindow) error {
		got = append(got, "limits "+windows[0].GetId())
		return nil
	}
	err = p.Serve(t.Context(), app.BridgeCaller{Node: "nodeX", Session: "sY", Limits: limits}, &app.Provider{ID: "pv"}, &apppb.BridgeTurn{Model: "m1"},
		func(e *apppb.BridgeEvent) error { got = append(got, e.GetModel()+e.GetText()); return nil })
	if err != nil || strings.Join(got, "|") != "m1|limits five_hour|served nodeX:sY/pv" {
		t.Fatalf("serve: %v %v", got, err)
	}
}

func TestClaudesInterfacesRunThroughThePlugin(t *testing.T) {
	t.Setenv(asPlugin, "1")
	dir := t.TempDir()
	p, err := Start(t.Context(), "test", []string{os.Args[0]}, Init{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)

	for _, c := range []reflect.Type{
		reflect.TypeFor[app.PermissionChanger](),
		reflect.TypeFor[app.Installed](), reflect.TypeFor[app.Shared](),
		reflect.TypeFor[app.CommandStopping](), reflect.TypeFor[app.CommandPortReporter](), reflect.TypeFor[app.Tasking](), reflect.TypeFor[app.Waker](), reflect.TypeFor[app.Pruner](),
		reflect.TypeFor[app.ArchiveStopper](), reflect.TypeFor[app.WakesChecker](),
		reflect.TypeFor[app.Stopping](), reflect.TypeFor[app.Forking](), reflect.TypeFor[app.ForkChecker](),
	} {
		if !p.Declares(c) {
			t.Fatalf("%v not declared", c)
		}
	}

	if err := p.CheckFork(app.SessionRef{ID: "s2", ForkFrom: "n1", ForkAt: "r1"}); err != nil {
		t.Fatalf("check fork: %v", err)
	}
	if err := p.CheckFork(app.SessionRef{ID: "s2", ForkFrom: "n1", ForkAt: "r0"}); !errors.Is(err, app.ErrForkPoint) || !strings.Contains(err.Error(), "compacted since") {
		t.Fatalf("check fork at a point it cannot go on from: %v", err)
	}

	if err := p.PrepareRewind(app.SessionRef{ID: "s1", Native: "n1", Rewinds: 3}); err != nil {
		t.Fatalf("prepare rewind: %v", err)
	}
	if err := p.PrepareRewind(app.SessionRef{ID: "s1", Native: "busy"}); err == nil || !strings.Contains(err.Error(), "carries work") {
		t.Fatalf("prepare rewind of a busy conversation: %v", err)
	}

	if got := p.Installed(); got != "claude-1.2.3" {
		t.Fatalf("installed %q", got)
	}
	if err := p.SetPermission(t.Context(), app.SessionRef{Permission: "ok"}); err != nil {
		t.Fatalf("set-permission: %v", err)
	}
	if err := p.SetPermission(t.Context(), app.SessionRef{Permission: "bad"}); err == nil {
		t.Fatal("set-permission took a level the agent refused")
	}

	elsewhere, err := p.Elsewhere(t.Context())
	if err != nil || len(elsewhere) != 1 || elsewhere[0].Native != "n1" || !elsewhere[0].Busy || !elsewhere[0].Terminal {
		t.Fatalf("elsewhere: %v %v", elsewhere, err)
	}
	if err := p.TakeOver(t.Context(), "n1"); err != nil {
		t.Fatalf("take-over: %v", err)
	}
	if err := p.TakeOver(t.Context(), "none"); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("take-over none: %v", err)
	}
	if live, err := p.Live(t.Context()); err != nil || !live["n1"].Equal(time.UnixMilli(1000)) {
		t.Fatalf("live: %v %v", live, err)
	}
	if err := p.StopCommand(t.Context(), app.SessionRef{ID: "s1", Native: "n1"}, "web", "active"); err != nil {
		t.Fatal(err)
	}
	if err := p.StopCommand(t.Context(), app.SessionRef{ID: "s1", Native: "n1"}, "web", "expired"); err == nil {
		t.Fatal("wrong run accepted by plugin")
	}
	if ports, err := p.CommandPorts(t.Context(), app.SessionRef{ID: "s1", Native: "n1"}, []string{"web"}); err != nil || len(ports) != 1 || ports[0].GetPort() != 8080 || ports[0].GetTask() != "web" {
		t.Fatalf("command ports: %v %v", ports, err)
	}
	got, err := p.Processes(t.Context())
	s2 := got["s2"]
	if w := s2.Wakeups; len(w) != 1 || w[0].GetKind() != apppb.WakeupKind_WAKEUP_KIND_SELF || w[0].GetDueMs() != 7 {
		t.Fatalf("wakeups: %v", w)
	}
	s2.Wakeups = nil
	if err != nil || !reflect.DeepEqual(got["s1"], app.Process{Pid: 4242, ProviderKnown: true, Carries: true}) ||
		!reflect.DeepEqual(s2, app.Process{Pid: 4343, Tasks: true, Wakes: "cron 17 3 * * *", MoreWakeups: 2, WakeupsStale: true}) ||
		!reflect.DeepEqual(got["s3"], app.Process{Pid: 4444, Idle: true}) || len(got) != 3 {
		t.Fatalf("processes: %v %v", got, err)
	}

	if err := p.StopForArchive(t.Context(), app.SessionRef{ID: "resting"}); err != nil {
		t.Fatalf("stop-for-archive: %v", err)
	}
	if err := p.StopForArchive(t.Context(), app.SessionRef{ID: "s1"}); err == nil {
		t.Fatal("archive used an unconditional stop")
	}
	if err := p.StopForArchive(t.Context(), app.SessionRef{ID: "scheduled"}); !errors.Is(err, app.ErrWakesUnknown) {
		t.Fatalf("stop-for-archive lost why it was refused: %v", err)
	}
	if err := p.StopForArchive(t.Context(), app.SessionRef{ID: "durable"}); !errors.Is(err, app.ErrWakesDurable) {
		t.Fatalf("stop-for-archive lost why it was refused: %v", err)
	}
	if err := p.CheckWakes(t.Context(), app.SessionRef{ID: "s1"}); err != nil {
		t.Fatalf("check-wakes: %v", err)
	}
	if err := p.CheckWakes(t.Context(), app.SessionRef{ID: "scheduled"}); !errors.Is(err, app.ErrWakesUnknown) {
		t.Fatalf("check-wakes: %v", err)
	}
	if err := p.StopSession(t.Context(), app.SessionRef{ID: "s1"}); err != nil {
		t.Fatalf("stop-session: %v", err)
	}
	if err := p.StopSession(t.Context(), app.SessionRef{ID: "s2"}); err == nil {
		t.Fatal("stop-session lost the agent's error")
	}
	if err := p.StartSession(t.Context(), app.SessionRef{ID: "s1", Native: "n1", Tools: []app.Tool{{Name: "look"}}}); err != nil {
		t.Fatalf("start-session: %v", err)
	}

	if !p.Awake(app.SessionRef{Native: "yes"}) || p.Awake(app.SessionRef{Native: "no"}) {
		t.Fatal("awake did not tell a woken session from a resting one")
	}
	if !p.Declares(reflect.TypeFor[app.Dormancy]()) || !p.Dormant(t.Context(), app.SessionRef{Native: "gone"}) || p.Dormant(t.Context(), app.SessionRef{Native: "no"}) {
		t.Fatal("the plugin did not distinguish a resting process from a stopped one")
	}
	followed := &recorded{}
	if err := p.FollowWoken(t.Context(), app.SessionRef{Native: "s"}, followed); err != nil {
		t.Fatalf("follow-woken: %v", err)
	}
	if strings.Join(followed.live, ",") != "followed-s" {
		t.Fatalf("follow-woken reported %v", followed.live)
	}
	if err := p.FollowWoken(t.Context(), app.SessionRef{Native: "none"}, &recorded{}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("follow-woken none: %v", err)
	}

	// Woken: the plugin reports a session that begins a turn on its own.
	woke := make(chan string, 1)
	p.Woken(func(id string) { woke <- id })
	select {
	case id := <-woke:
		if id != "woken-1" {
			t.Fatalf("woke %q", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the plugin reported no woken session")
	}

	// Holder: the plugin says which turn earlier work would hold.
	if held, err := p.Held(t.Context(), app.SessionRef{ID: "s1", Model: "carried"}); err != nil || !held {
		t.Fatalf("holds: %v %v", held, err)
	}
	if held, err := p.Held(t.Context(), app.SessionRef{ID: "s1", Model: "other"}); err != nil || held {
		t.Fatalf("holds another: %v %v", held, err)
	}

	// Settler: the plugin reports a session whose earlier work settled.
	settled := make(chan string, 1)
	p.Settles(func(id string) { settled <- id })
	select {
	case id := <-settled:
		if id != "settled-1" {
			t.Fatalf("settled %q", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the plugin reported no settled session")
	}

	// Pruner: the plugin asks the Node which sessions have tasks running,
	// a reverse call it makes while the Node waits for "prune".
	p.PruneAround(nodeTasks)
	if b, err := os.ReadFile(filepath.Join(dir, "tasked")); err != nil || string(b) != "busy=true/true idle=false/true unread=false/false" {
		t.Fatalf("the plugin was told %q %v", b, err)
	}
}

func TestDetachHasThePluginLetGoOfItsSessions(t *testing.T) {
	t.Setenv(asPlugin, "1")
	for _, tc := range []struct {
		name string
		stop func(*Plugin)
		want string
	}{
		{"detach", (*Plugin).Detach, "detach"},
		{"close", (*Plugin).Close, "close"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p, err := Start(t.Context(), "test", []string{os.Args[0]}, Init{Dir: dir})
			if err != nil {
				t.Fatal(err)
			}
			p.PruneAround(nodeTasks)
			tc.stop(p)
			b, err := os.ReadFile(filepath.Join(dir, "stopped"))
			if err != nil || string(b) != tc.want {
				t.Fatalf("the plugin stopped as %q %v, not %q", b, err, tc.want)
			}
			// Which sessions to let go of is asked while the Node answers.
			if b, _ := os.ReadFile(filepath.Join(dir, "handover")); tc.want == "detach" && string(b) != "busy=true/true" {
				t.Fatalf("the plugin was told %q as it detached", b)
			}
		})
	}
}

// An answer too long to send is answered as an error, where it was
// dropped and left its call waiting.
func TestAnAnswerTooLongToSendIsAnError(t *testing.T) {
	p := start(t)
	done := make(chan error, 1)
	go func() {
		_, _, err := p.Subagent(t.Context(), app.SessionRef{ID: "s"}, "huge")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("an answer too long to send was taken")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the call is still waiting for its answer")
	}
}

func TestStoppingATurnReachesThePlugin(t *testing.T) {
	p := start(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- p.Turn(ctx, app.SessionRef{ID: "s"}, app.Prompt{Text: "hang"}, &recorded{}) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("turn ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the turn did not stop")
	}
}

func TestAPluginThatStopsIsStartedAgain(t *testing.T) {
	p := start(t)
	if err := p.Turn(t.Context(), app.SessionRef{ID: "s"}, app.Prompt{Text: "die"}, &recorded{}); !errors.Is(err, ErrStopped) {
		t.Fatalf("turn ended with %v", err)
	}
	if items, err := p.Project([]byte("again")); err != nil || items[0].GetId() != "again" {
		t.Fatalf("after it stopped: %v %v", items, err)
	}
}

func TestAPluginThatCannotRunIsNotStarted(t *testing.T) {
	t.Setenv(asPlugin, "1")
	if _, err := Start(t.Context(), "test", []string{os.Args[0]}, Init{}); err == nil || err.Error() != "test: no directory" {
		t.Fatalf("started: %v", err)
	}
}

func TestAPluginCanSuppressTelemetryForABridgedTurn(t *testing.T) {
	p := start(t)
	s := app.SessionRef{ID: "s1", Provider: &app.Provider{ID: "bridge", Bridged: true}}
	if err := p.Turn(t.Context(), s, app.Prompt{Text: "bridged"}, &recorded{}); err != nil {
		t.Fatal(err)
	}
}

func TestEarlierWorkSurvivesThePluginErrorBoundary(t *testing.T) {
	err := fmt.Errorf("synthetic agent: %w", app.ErrEarlierWork)
	got := fromWire(toWire(err))
	if !errors.Is(got, app.ErrEarlierWork) || got.Error() != err.Error() {
		t.Fatalf("recovery lost: %v", got)
	}
	if errors.Is(fromWire(&wireError{Message: err.Error()}), app.ErrEarlierWork) {
		t.Fatal("message text supplied a recovery code")
	}
}

func TestTransientProcessFailureKeepsItsKind(t *testing.T) {
	for _, err := range []error{app.ErrTransient, ErrStopped} {
		if !errors.Is(fromWire(toWire(err)), app.ErrTransient) {
			t.Fatal("process retry kind was lost")
		}
	}
}

func (o *recorded) Submitted() { o.submitted = true }

type instructionAgent struct{ testAgent }

func (instructionAgent) BridgeGlobalInstructions() bool { return true }

func TestBridgeInstructionDisclosureCrossesPluginBoundary(t *testing.T) {
	plain := start(t)
	if plain.BridgeGlobalInstructions() {
		t.Fatal("undeclared disclosure became true")
	}
	declared := startAs(t, "bridge-instructions")
	if !declared.Declares(reflect.TypeFor[app.BridgeInstructions]()) || !declared.BridgeGlobalInstructions() {
		t.Fatal("declared bridge instruction effect was lost")
	}
}

func TestLoginOutcomesSurvivePluginBoundary(t *testing.T) {
	for _, err := range []error{app.ErrTurnStopped, app.ErrOAuthRevoked, app.ErrOAuthExpired} {
		if got := fromWire(toWire(err)); !errors.Is(got, err) || got.Error() != err.Error() {
			t.Errorf("lost turn outcome %v", err)
		}
	}
}

func TestHomeOAuthDenialKeepsSignInSignal(t *testing.T) {
	for _, denial := range []error{app.ErrOAuthExpired, app.ErrOAuthRevoked} {
		err := errors.Join(denial, app.ErrSignedOut)
		got := fromWire(toWire(err))
		if !errors.Is(got, denial) || !errors.Is(got, app.ErrSignedOut) {
			t.Error("lost home login state across the plugin boundary")
		}
		if errors.Is(fromWire(toWire(denial)), app.ErrSignedOut) {
			t.Error("a provider denial signed out the home account")
		}
	}
}

// A plugin that stops unasked wakes what waits on it to settle, without a
// call starting it again first, and again once it has started anew.
func TestAStoppedPluginWakesWhatWaitsOnIt(t *testing.T) {
	p := start(t)
	settled := make(chan string, 8)
	p.Settles(func(id string) { settled <- id })
	next := func() string {
		select {
		case id := <-settled:
			return id
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was woken")
			return ""
		}
	}
	if id := next(); id != "settled-1" {
		t.Fatalf("settled %q", id)
	}
	_ = p.Turn(t.Context(), app.SessionRef{ID: "s"}, app.Prompt{Text: "die"}, &recorded{})
	if id := next(); id != "" {
		t.Fatalf("on stopping, woke %q", id)
	}
	if _, err := p.conn(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{next(): true, next(): true}
	if !got[""] || !got["settled-1"] {
		t.Fatalf("on starting again, woke %v", got)
	}
}

type accountsPluginAgent struct {
	testAgent
	supported bool
}

func (a accountsPluginAgent) AgentAccounts() bool { return a.supported }

func (a accountsPluginAgent) AccountPlanLimits(_ context.Context, p *app.Provider, afterTurn bool) ([]*apppb.LimitWindow, error) {
	if p != nil && p.ID == "later-id" && afterTurn {
		return nil, &app.PlanLater{After: 2 * time.Second}
	}
	used := 0.25
	id := "default"
	if p != nil {
		id = p.ID
	}
	return []*apppb.LimitWindow{{
		Id:           "win-" + id,
		Label:        "5 hours",
		Kind:         apppb.LimitKind_LIMIT_KIND_FIVE_HOUR,
		UsedFraction: &used,
		Status:       apppb.LimitStatus_LIMIT_STATUS_OK,
	}}, nil
}

func (a accountsPluginAgent) AccountProbe(_ context.Context, providerID string, discover bool) (*apppb.PluginAccountProbeResult, error) {
	if providerID == "signedout" {
		return &apppb.PluginAccountProbeResult{SignedOut: true}, nil
	}
	var models []*apppb.Model
	if discover {
		models = []*apppb.Model{{Id: "model-" + providerID}}
	}
	return &apppb.PluginAccountProbeResult{
		Account: &apppb.AgentAccount{Label: "Google AI Pro", Email: providerID + "@example.com"},
		Models:  models,
	}, nil
}

func (a accountsPluginAgent) AccountSignIn(ctx context.Context, providerID, expectedEmail string, challenge func(context.Context, app.SignInChallenge) (string, error)) (*apppb.PluginAccountSignInResult, error) {
	code, err := challenge(ctx, app.SignInChallenge{
		URL:     "https://accounts.google.com/o/oauth2/v2/auth?id=" + providerID,
		Expires: time.UnixMilli(1700000000000),
	})
	if err != nil {
		return &apppb.PluginAccountSignInResult{Problem: "sign-in canceled"}, nil
	}
	if code != "valid-code" {
		return &apppb.PluginAccountSignInResult{Problem: "sign-in failed"}, nil
	}
	email := expectedEmail
	if email == "" {
		email = "signed@example.com"
	}
	return &apppb.PluginAccountSignInResult{
		SignedIn: true,
		Account:  &apppb.AgentAccount{Label: "Google AI Pro", Email: email},
		Models:   []*apppb.Model{{Id: "gemini-pro"}},
	}, nil
}

func (a accountsPluginAgent) AccountDelete(_ context.Context, providerID string) error {
	if providerID == "fail-delete" {
		return errors.New("delete failed")
	}
	return nil
}

func (a accountsPluginAgent) AccountSwitchSupported() bool { return a.supported }

func (a accountsPluginAgent) AccountTransfer(_ context.Context, native, fromID, toID string) error {
	if native == "fail-transfer" {
		return errors.New("transfer failed")
	}
	if native == "" || fromID == toID {
		return errors.New("invalid transfer args")
	}
	return nil
}

func (a accountsPluginAgent) AccountTransferFinish(_ context.Context, native, _, _ string, _ bool) error {
	if native == "fail-finish" {
		return errors.New("finish failed")
	}
	return nil
}

func TestAgentAccountsPluginRoundTrip(t *testing.T) {
	off := startAs(t, "agent-accounts-off")
	if off.Declares(reflect.TypeFor[app.AgentAccounts]()) || off.AgentAccounts() {
		t.Fatal("unsupported plugin declared AgentAccounts")
	}
	if off.Declares(reflect.TypeFor[app.AccountSwitcher]()) || off.AccountSwitchSupported() {
		t.Fatal("unsupported plugin declared AccountSwitcher")
	}

	p := startAs(t, "agent-accounts")
	if !p.Declares(reflect.TypeFor[app.AgentAccounts]()) || !p.AgentAccounts() {
		t.Fatal("plugin did not declare AgentAccounts")
	}
	if !p.Declares(reflect.TypeFor[app.AccountSwitcher]()) || !p.AccountSwitchSupported() {
		t.Fatal("plugin did not declare AccountSwitcher")
	}

	// Probe roundtrip (discover=true and signed out).
	probe, err := p.AccountProbe(t.Context(), "acct1", true)
	if err != nil || probe.GetSignedOut() || probe.GetAccount().GetEmail() != "acct1@example.com" || len(probe.GetModels()) != 1 {
		t.Fatalf("AccountProbe = %+v, %v", probe, err)
	}
	so, err := p.AccountProbe(t.Context(), "signedout", false)
	if err != nil || !so.GetSignedOut() {
		t.Fatalf("signed-out probe = %+v, %v", so, err)
	}

	// Structured sign-in reverse-call challenge -> code roundtrip.
	var gotURL string
	res, err := p.AccountSignIn(t.Context(), "acct1", "alice@example.com", func(_ context.Context, ch app.SignInChallenge) (string, error) {
		gotURL = ch.URL
		return "valid-code", nil
	})
	if err != nil || !res.GetSignedIn() || res.GetAccount().GetEmail() != "alice@example.com" || !strings.Contains(gotURL, "accounts.google.com") {
		t.Fatalf("AccountSignIn = %+v, url=%q, err=%v", res, gotURL, err)
	}

	// Per-account plan limits + PlanLater roundtrip.
	wins, err := p.AccountPlanLimits(t.Context(), &app.Provider{ID: "acct1", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT}, false)
	if err != nil || len(wins) != 1 || wins[0].GetId() != "win-acct1" {
		t.Fatalf("AccountPlanLimits = %+v, %v", wins, err)
	}
	_, err = p.AccountPlanLimits(t.Context(), &app.Provider{ID: "later-id", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT}, true)
	var later *app.PlanLater
	if !errors.As(err, &later) || later.After != 2*time.Second {
		t.Fatalf("AccountPlanLimits PlanLater = %v", err)
	}

	// Delete roundtrip.
	if err := p.AccountDelete(t.Context(), "acct1"); err != nil {
		t.Fatalf("AccountDelete = %v", err)
	}
	if err := p.AccountDelete(t.Context(), "fail-delete"); err == nil {
		t.Fatal("AccountDelete error lost across boundary")
	}

	// Account transfer & finish roundtrip.
	if err := p.AccountTransfer(t.Context(), "sess-1", "acct1", "acct2"); err != nil {
		t.Fatalf("AccountTransfer = %v", err)
	}
	if err := p.AccountTransfer(t.Context(), "fail-transfer", "acct1", "acct2"); err == nil {
		t.Fatal("AccountTransfer error lost across boundary")
	}
	if err := p.AccountTransferFinish(t.Context(), "sess-1", "acct1", "acct2", true); err != nil {
		t.Fatalf("AccountTransferFinish = %v", err)
	}
	if err := p.AccountTransferFinish(t.Context(), "fail-finish", "acct1", "acct2", false); err == nil {
		t.Fatal("AccountTransferFinish error lost across boundary")
	}
}
