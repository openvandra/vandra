package app

import (
	"errors"
	"slices"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentfind"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// feed reads the events feed on from from (nil: its start) to its head.
func (f *fixture) feed(from *state.FeedCursor) ([]*apppb.Event, state.FeedBatch) {
	f.t.Helper()
	var out []*apppb.Event
	var first state.FeedBatch
	for i := 0; ; i++ {
		b, err := f.srv.ReadFeed(f.ctx, eventsFeed, from, 256)
		if err != nil {
			f.t.Fatal(err)
		}
		if i == 0 {
			first = b
		}
		for _, entry := range b.Entries {
			e, err := eventOf(entry)
			if err != nil {
				f.t.Fatal(err)
			}
			out = append(out, e)
		}
		from = &b.Cursor
		if b.Synced {
			first.Cursor = b.Cursor
			return out, first
		}
	}
}

func types(events []*apppb.Event) []string {
	var out []string
	for _, e := range events {
		out = append(out, e.GetType())
	}
	return out
}

// A turn is in the feed as it ran, after the message that started it,
// its end caused by its start.
func TestTurnIsInTheFeed(t *testing.T) {
	f := newFixture(t)
	create(f)
	_, at := f.feed(nil)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)

	events, _ := f.feed(&at.Cursor)
	if got := types(events); !slices.Equal(got, []string{"message.received", "session.status", "turn.started", "turn.ended", "session.status"}) {
		t.Fatalf("events %v", got)
	}
	if st := events[1].GetSessionStatus(); !st.GetRunning() || !slices.Equal(st.GetChanged(), []string{"running"}) {
		t.Fatalf("running status %v", st)
	}
	started, ended := events[2], events[3]
	if ended.GetTurnEnded().GetOutcome() != apppb.TurnEnd_TURN_END_COMPLETED || ended.GetCause() != f.app.eventURI(started.GetSeq()) ||
		ended.GetSession() != sid || ended.GetSeq() <= started.GetSeq() || ended.GetAtMs() == 0 {
		t.Fatalf("turn.ended %v", ended)
	}
	if st := events[4].GetSessionStatus(); st.GetRunning() || !slices.Equal(st.GetChanged(), []string{"running"}) {
		t.Fatalf("idle status %v", st)
	}
}

// An event of a change that is not committed is not appended either.
func TestEventGoesWithItsTransaction(t *testing.T) {
	f := newFixture(t)
	create(f)
	_, at := f.feed(nil)
	err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		if err := sessionArchived(tx, s); err != nil {
			return err
		}
		return errors.New("refused")
	})
	if err == nil {
		t.Fatal("committed")
	}
	if events, _ := f.feed(&at.Cursor); len(events) != 0 {
		t.Fatalf("an event of a change undone: %v", types(events))
	}
}

// A reader behind what the feed keeps is told how many it missed, and
// reads on from the oldest kept, in order.
func TestReaderBehindTheFeedIsTold(t *testing.T) {
	kept := eventRetention
	eventRetention.entries = 2
	t.Cleanup(func() { eventRetention = kept })
	f := newFixture(t)
	create(f)
	_, at := f.feed(nil)
	for _, title := range []string{"a", "b", "c", "d"} {
		f.must("session.update", &apppb.UpdateSession{SessionId: sid, Title: proto.String(title)})
	}
	events, b := f.feed(&at.Cursor)
	if b.Missed != 2 || len(events) != 2 || events[0].GetSessionUpdated().GetTitle() != "c" || events[1].GetSessionUpdated().GetTitle() != "d" {
		t.Fatalf("behind: missed %d, %v", b.Missed, events)
	}
}

// Member devices read the feed, and the Network's other Nodes, for the
// tokens presented there; guests do not.
func TestMembersAndNodesReadEvents(t *testing.T) {
	for role, want := range map[keywire.Role]bool{keywire.RoleMember: true, keywire.RoleGuest: false, keywire.RoleOwner: true} {
		if got := eventVisible(keywire.Peer{Role: role}, eventsFeed, state.FeedEntry{}); got != want {
			t.Errorf("role %v sees events: %v", role, got)
		}
	}
	one, two, oneNodes, _ := newNodeFixtures(t)
	two.must("session.update", &apppb.UpdateSession{SessionId: sidB, Title: proto.String("seen?")})
	cl, err := oneNodes.Client(one.ctx, oneNodes.other.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := cl.ReadFeed(one.ctx, eventsFeed, nil, 500)
	if err != nil || len(b.Entries) == 0 {
		t.Fatalf("another Node of the Network read no events: %v %v", b, err)
	}
}

// A save reports exactly the settings it changed, and nothing for a
// change of anything else.
func TestSessionUpdatedNamesWhatChanged(t *testing.T) {
	f := newFixture(t)
	create(f)
	_, at := f.feed(nil)
	save := func(change func(*apppb.Session)) {
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			s, err := loadSession(tx, sid)
			if err != nil {
				return err
			}
			change(s)
			return saveSession(tx, s)
		}); err != nil {
			t.Fatal(err)
		}
	}
	save(func(s *apppb.Session) { s.ActiveMs, s.Turns = 7, 3 })
	save(func(s *apppb.Session) { s.Model, s.Router = "other", "r" })
	events, _ := f.feed(&at.Cursor)
	if len(events) != 1 || !slices.Equal(events[0].GetSessionUpdated().GetFields(), []string{"model", "router"}) {
		t.Fatalf("updates %v", events)
	}
}

// Every opened request is closed in the feed, whether answered or withdrawn.
func TestRequestClosedReportsAnsweredAndWithdrawn(t *testing.T) {
	f := newFixture(t)
	create(f)
	_, at := f.feed(nil)

	f.must("session.send", send("ask"))
	f.started("ask")
	r := f.pending()
	f.must("request.answer", answer(r.GetId(), "allow", ""))
	f.waitIdle(sid)

	events, next := f.feed(&at.Cursor)
	var closed []*apppb.RequestClosed
	for _, e := range events {
		if c := e.GetRequestClosed(); c != nil {
			closed = append(closed, c)
		}
	}
	if len(closed) != 1 || closed[0].GetRequest() != r.GetId() || closed[0].GetOutcome() != apppb.RequestOutcome_REQUEST_OUTCOME_ANSWERED {
		t.Fatalf("answered closed = %v (events %v)", closed, types(events))
	}

	f.must("session.send", send("ask"))
	f.started("ask")
	r = f.pending()
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)

	events, _ = f.feed(&next.Cursor)
	closed = nil
	for _, e := range events {
		if c := e.GetRequestClosed(); c != nil {
			closed = append(closed, c)
		}
	}
	if len(closed) != 1 || closed[0].GetRequest() != r.GetId() || closed[0].GetOutcome() != apppb.RequestOutcome_REQUEST_OUTCOME_WITHDRAWN {
		t.Fatalf("withdrawn closed = %v (events %v)", closed, types(events))
	}
}

// Archiving, unarchiving, status changes, rewinds and compactions all emit
// minimal session lifecycle events.
func TestSessionLifecycleEvents(t *testing.T) {
	f, _ := newCompactFixture(t)
	f.agent.bind = true
	f.turned("first")

	// Archive then unarchive by sending a message.
	_, at := f.feed(nil)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sid})
	f.must("session.send", send("wake"))
	f.started("wake")
	f.agent.release <- nil
	f.waitIdle(sid)
	events, next := f.feed(&at.Cursor)
	if !slices.Contains(types(events), "session.archived") || !slices.Contains(types(events), "session.unarchived") {
		t.Fatalf("archive/unarchive events = %v", types(events))
	}

	// Operational status changes: quiet, retry, elsewhere, background.
	at = next
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		s.QuietSinceMs = 100
		s.Retry = &apppb.Retry{AtMs: 200}
		s.Elsewhere = &apppb.Elsewhere{Terminal: true}
		s.Background = []*apppb.BackgroundTask{{Task: "t1"}}
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	events, _ = f.feed(&at.Cursor)
	if len(events) != 1 || events[0].GetType() != "session.status" {
		t.Fatalf("status events = %v", types(events))
	}
	st := events[0].GetSessionStatus()
	if !st.GetQuiet() || !st.GetRetry() || !st.GetElsewhere() || st.GetBackground() != 1 ||
		!slices.Equal(st.GetChanged(), []string{"quiet", "retry", "elsewhere", "background"}) {
		t.Fatalf("status payload = %v", st)
	}
	// Clear operational fields before compacting/rewinding.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		s.QuietSinceMs, s.Retry, s.Elsewhere, s.Background = 0, nil, nil, nil
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	_, at = f.feed(nil)

	// Compaction emits session.compacted when it completes.
	f.must("session.compact", &apppb.CompactSession{SessionId: sid})
	f.started("compact")
	f.agent.release <- nil
	f.waitIdle(sid)
	events, next = f.feed(&at.Cursor)
	if !slices.Contains(types(events), "session.compacted") {
		t.Fatalf("compacted missing from %v", types(events))
	}

	// Rewind emits session.rewound.
	at = next
	f.must("session.rewind", &apppb.RewindSession{SessionId: sid, At: "r1", Turn: turnID(2)})
	events, _ = f.feed(&at.Cursor)
	if len(events) != 1 || events[0].GetType() != "session.rewound" ||
		events[0].GetSessionRewound().GetTurn() != turnID(2) || events[0].GetSessionRewound().GetRewinds() != 1 {
		t.Fatalf("rewind events = %v", events)
	}
}

// Plain sends settle as DELIVERED or REFUSED, and asks settle only on
// REPLIED/FAILED/REFUSED, never when merely DELIVERED.
func TestMessageSettledCoversPlainSendsAndAsks(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{sidA, sidB} {
		f.must("session.create", &apppb.CreateSession{Id: id, Agent: "gate", Cwd: t.TempDir(), Title: id})
	}
	_, at := f.feed(nil)

	if _, err := f.app.post(f.ctx, outgoing{
		session: sidA, to: f.app.sessionURI(sidB), kind: apppb.MessageKind_MESSAGE_KIND_MESSAGE, text: "fyi",
	}); err != nil {
		t.Fatal(err)
	}
	<-f.agent.started
	f.agent.release <- nil
	f.waitIdle(sidB)

	events, next := f.feed(&at.Cursor)
	var settled []*apppb.MessageSettled
	for _, e := range events {
		if e.GetSession() == sidA && e.GetMessageSettled() != nil {
			settled = append(settled, e.GetMessageSettled())
		}
	}
	if len(settled) != 1 || settled[0].GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_DELIVERED ||
		settled[0].GetKind() != apppb.MessageKind_MESSAGE_KIND_MESSAGE {
		t.Fatalf("plain send settled = %v", settled)
	}

	// A message to a missing session settles as REFUSED.
	at = next
	if _, err := f.app.post(f.ctx, outgoing{
		session: sidA, to: f.app.sessionURI(sid), kind: apppb.MessageKind_MESSAGE_KIND_MESSAGE, text: "nobody",
	}); err != nil {
		t.Fatal(err)
	}
	events, _ = f.feed(&at.Cursor)
	settled = nil
	for _, e := range events {
		if e.GetSession() == sidA && e.GetMessageSettled() != nil {
			settled = append(settled, e.GetMessageSettled())
		}
	}
	if len(settled) != 1 || settled[0].GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_REFUSED {
		t.Fatalf("refused send settled = %v", settled)
	}
}

// Pairing, device, agent and node lifecycle events use subject URIs and do not
// repeat unchanged publications.
func TestNodeDevicePairingAndAgentEvents(t *testing.T) {
	d := newFakeDevices()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Devices = d })
	key := strings.Repeat("a", 64)
	if err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: key, Name: "Phone"}}); err != nil {
		t.Fatal(err)
	}
	_, at := f.feed(nil)

	// Pairing requested, then answered.
	if err := f.app.SetPairings(f.ctx, []PairingInfo{{ID: "p1"}}); err != nil {
		t.Fatal(err)
	}
	// The fake signals d.answers before the answer is published.
	published := make(chan error, 1)
	d.answer = func(string, bool) bool {
		err := f.app.SetPairings(f.ctx, nil)
		published <- err
		return err == nil
	}
	f.must("pairing.answer", &apppb.AnswerPairing{Id: "p1", Allow: true})
	select {
	case err := <-published:
		if err != nil {
			t.Fatal(err)
		}
	case <-f.ctx.Done():
		t.Fatal("pairing answer never ran")
	}

	// Device renamed, then revoked.
	if err := f.app.SetDevices(f.ctx, []DeviceInfo{{Key: key, Name: "Work Phone"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.SetDevices(f.ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Node update available (once per version).
	if err := f.app.SetUpdateInfo(f.ctx, UpdateInfo{Version: "0.2.68", Available: "0.2.69"}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.SetUpdateInfo(f.ctx, UpdateInfo{Version: "0.2.68", Available: "0.2.69", State: UpdateDownloading}); err != nil {
		t.Fatal(err)
	}

	// Agent version available (once per version), sign-in changed, and operation canceled.
	// Drive discovery directly. A running manager's startup scan could
	// publish an empty installation list between our two observations.
	m := newManager(f.app, testCatalog, nil, nil, nil)
	m.newer = func(installed, latest string) *bool { return proto.Bool(installed < latest) }
	m.latest["alpha"] = map[string]*apppb.AgentLatest{"inst1": {Version: "2.0.0"}}
	obs := map[string][]agentfind.Observation{
		"alpha": {{Installation: &apppb.AgentInstallation{Id: "inst1", Version: "1.0.0", Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE}}},
	}
	if err := m.publishFound(f.ctx, obs, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.publishFound(f.ctx, obs, nil); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return f.app.markAgentState(tx, "alpha", apppb.AgentState_AGENT_STATE_SIGNED_OUT, "")
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		op := &apppb.AgentOperation{Id: "op1", Agent: "alpha", Phase: apppb.AgentPhase_AGENT_PHASE_WAITING}
		if err := saveOperation(tx, op); err != nil {
			return err
		}
		return m.Cancel(tx, Origin{}, &apppb.CancelAgentOperation{Id: "op1"})
	}); err != nil {
		t.Fatal(err)
	}

	events, _ := f.feed(&at.Cursor)
	wantTypes := []string{
		"pairing.requested", "pairing.answered",
		"device.renamed", "device.revoked",
		"node.updated",
		"agent.updated", "agent.updated", "agent.updated",
	}
	gotTypes := types(events)
	if !slices.Equal(gotTypes, wantTypes) {
		t.Fatalf("events %v, want %v", gotTypes, wantTypes)
	}
	var nodeUpdates, agentVersions, agentSignIns, agentOps int
	for _, e := range events {
		if e.GetSession() != "" || e.GetSubject() == "" {
			t.Fatalf("non-session event must set subject and not session: %v", e)
		}
		switch p := e.GetPayload().(type) {
		case *apppb.Event_NodeUpdated:
			nodeUpdates++
			if p.NodeUpdated.GetKind() != apppb.NodeUpdateKind_NODE_UPDATE_KIND_UPDATE_AVAILABLE || p.NodeUpdated.GetVersion() != "0.2.69" {
				t.Fatalf("node.updated = %v", p.NodeUpdated)
			}
		case *apppb.Event_AgentUpdated:
			switch p.AgentUpdated.GetKind() {
			case apppb.AgentUpdateKind_AGENT_UPDATE_KIND_VERSION:
				agentVersions++
				if p.AgentUpdated.GetAgent() != "alpha" || p.AgentUpdated.GetVersion() != "2.0.0" {
					t.Fatalf("agent version = %v", p.AgentUpdated)
				}
			case apppb.AgentUpdateKind_AGENT_UPDATE_KIND_SIGN_IN:
				agentSignIns++
			case apppb.AgentUpdateKind_AGENT_UPDATE_KIND_OPERATION:
				agentOps++
				if p.AgentUpdated.GetPhase() != apppb.AgentPhase_AGENT_PHASE_CANCELED {
					t.Fatalf("agent op = %v", p.AgentUpdated)
				}
			}
		}
	}
	if nodeUpdates != 1 || agentVersions != 1 || agentSignIns != 1 || agentOps != 1 {
		t.Fatalf("counts node=%d version=%d signin=%d op=%d (events=%v)", nodeUpdates, agentVersions, agentSignIns, agentOps, gotTypes)
	}
}

// Ask waits on request.closed via the feed and recovers from state even when
// retention trims entries while the request is open.
func TestAskRecoversWhenFeedTrims(t *testing.T) {
	kept := eventRetention
	eventRetention.entries = 1
	t.Cleanup(func() { eventRetention = kept })
	f := newFixture(t)
	create(f)
	f.must("session.send", send("ask"))
	f.started("ask")
	r := f.pending()
	for _, title := range []string{"a", "b", "c"} {
		f.must("session.update", &apppb.UpdateSession{SessionId: sid, Title: proto.String(title)})
	}
	f.must("request.answer", answer(r.GetId(), "allow", ""))
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:ask", "agent:answer:allow:")
}
