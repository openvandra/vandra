package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// farDue is a time no test comes near.
var farDue = time.Date(2130, 1, 2, 3, 4, 0, 0, time.UTC).UnixMilli()

func wakesAt(ms int64) []*apppb.ScheduledWakeup {
	return []*apppb.ScheduledWakeup{{Kind: apppb.WakeupKind_WAKEUP_KIND_RECURRING, Schedule: "4 3 * * *", DueMs: ms}}
}

// keptProcess is one at rest, with a wakeup scheduled.
func keptProcess() Process {
	return Process{Pid: 7, Wakes: "next at some time", Wakeups: wakesAt(farDue)}
}

// waits gives session id's process what it says it is at, its session last
// used at active.
func (agent *residentAgent) waits(f *fixture, id string, p Process, active int64) {
	agent.processes.Store(id, p)
	f.edit(id, func(s *apppb.Session) { s.ActiveMs = active })
}

// trims has the Node look for processes to stop, with memory short or not,
// and waits for those to be done with.
func (f *fixture) trims(short bool) int {
	f.t.Helper()
	asked, err := f.app.trimWaking(f.ctx, 64<<30, short, time.Now())
	if err != nil {
		f.t.Fatal(err)
	}
	f.stopsDone()
	return asked
}

func (f *fixture) stopsDone() {
	f.t.Helper()
	f.eventually("stops are done", func() bool {
		f.app.mu.Lock()
		defer f.app.mu.Unlock()
		return len(f.app.stopAsks)+len(f.app.stopping) == 0
	})
}

func (f *fixture) record(id string, turn int64) *apppb.TurnOutcome {
	f.t.Helper()
	var o *apppb.TurnOutcome
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		r, _, err := loadTurn(tx, id, turnID(turn))
		o = r.GetOutcome()
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return o
}

// Past the most a machine keeps, the session longest without a turn loses
// its process, having said so first: it says so still once the Node starts
// again and other turns follow.
func TestWakeupsPastTheMostKeptAreStoppedAndSaid(t *testing.T) {
	startsProcesses(t)
	f, agent, older := residentChild(t)
	newer := f.startedChild("review", 4)
	f.waitIdle(newer)
	f.waitIdle(sidA)
	agent.waits(f, older, keptProcess(), 1000)
	agent.waits(f, newer, keptProcess(), 2000)
	if n := f.trims(false); n != 0 {
		t.Fatalf("stopped %d with room for them", n)
	}
	_, _, others, err := f.app.wakingNow(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := others; i < wakingRoom-1; i++ {
		agent.processes.Store(fmt.Sprintf("other-%d", i), Process{})
	}
	var said *apppb.TurnNote
	agent.stopSession = func(id string) error {
		said = f.session(id).GetLastTurn().GetNote()
		return nil
	}
	if n := f.trims(false); n != 1 {
		t.Fatalf("asked %d to stop, want 1", n)
	}
	if _, live := agent.processes.Load(older); live {
		t.Fatal("the longest unused goes on")
	}
	agent.runs(t, newer)
	if w := said.GetWakeupsStopped(); w.GetReason() != apppb.WakeupsStopReason_WAKEUPS_STOP_REASON_TOO_MANY || w.GetMost() != 1 || said.GetAtMs() == 0 ||
		len(w.GetWakeups()) != 1 || w.GetWakeups()[0].GetDueMs() != farDue || w.GetWakeups()[0].GetSchedule() != "4 3 * * *" {
		t.Fatalf("said %v before it stopped", said)
	}

	turn := f.session(older).GetTurns()
	f.stop()
	f.restart()
	if got := f.session(older).GetLastTurn().GetNote(); !proto.Equal(got, said) {
		t.Fatalf("says %v after a restart", got)
	}
	f.goesOn(older)
	if got := f.session(older).GetLastTurn().GetNote(); got != nil {
		t.Fatalf("the next turn says %v", got)
	}
	if got := f.record(older, turn); !proto.Equal(got.GetNote(), said) {
		t.Fatalf("its record says %v", got)
	}
}

func TestMemoryShortSparesWhatIsAtWork(t *testing.T) {
	f, agent, child := residentChild(t)
	with := func(change func(*Process)) Process {
		p := keptProcess()
		change(&p)
		return p
	}
	for name, p := range map[string]Process{
		"tasks":              with(func(p *Process) { p.Tasks = true }),
		"an earlier Node":    with(func(p *Process) { p.Carries = true }),
		"about to wake":      with(func(p *Process) { p.Wakeups[0].DueMs = time.Now().Add(time.Minute).UnixMilli() }),
		"due at some time":   with(func(p *Process) { p.Wakeups[0].DueMs, p.Wakeups[0].Schedule = 0, "" }),
		"one of many unsaid": with(func(p *Process) { p.Wakeups[0].DueMs, p.MoreWakeups = 0, 1 }),
		"none told of":       with(func(p *Process) { p.Wakeups = nil }),
		"nothing known":      {},
	} {
		agent.waits(f, child, p, 1000)
		if n := f.trims(true); n != 0 {
			t.Errorf("%s: stopped", name)
		}
		agent.runs(t, child)
	}
	agent.waits(f, child, keptProcess(), 1000)
	f.edit(child, func(s *apppb.Session) { s.Background = []*apppb.BackgroundTask{{Task: "t", Call: "c"}} })
	if n := f.trims(true); n != 0 {
		t.Error("stopped with a background task")
	}
	f.edit(child, func(s *apppb.Session) { s.Background = nil })
	if n := f.trims(true); n != 1 {
		t.Fatalf("stopped %d of one at rest", n)
	}
	if _, live := agent.processes.Load(child); live {
		t.Fatal("still runs")
	}
	f.must("session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: child})
}

// ranUntil has session id's latest turn have ended at.
func (f *fixture) ranUntil(id string, at time.Time) {
	f.t.Helper()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		_, r, err := lastRecord(tx, id)
		if err != nil {
			return err
		}
		r.EndedMs = at.UnixMilli()
		return saveTurn(tx, id, r)
	}); err != nil {
		f.t.Fatal(err)
	}
}

// A list that may have changed since is no proof that nothing is about to
// fire, until what could have been set by itself is past; and it holds no
// process for good. The session then says that there may have been others.
func TestAStaleListHoldsAProcessForAWhile(t *testing.T) {
	f, agent, child := residentChild(t)
	// Its schedule cannot be read, and would hold it for good.
	const unread = "not cron"
	stale := func(due time.Time, schedule string) Process {
		return Process{Pid: 7, Wakes: "next at some time", WakeupsStale: true,
			Wakeups: []*apppb.ScheduledWakeup{{Schedule: schedule, DueMs: due.UnixMilli()}}}
	}
	now := time.Now()
	for name, c := range map[string]struct {
		ended, due time.Time
		schedule   string
	}{
		"ran within the hour": {now.Add(-69 * time.Minute), now.Add(24 * time.Hour), unread},
		"due soon as listed":  {now.Add(-2 * time.Hour), now.Add(time.Minute), unread},
		"due soon once more":  {now.Add(-2 * time.Hour), now.Add(-time.Hour), "* * * * *"},
	} {
		agent.waits(f, child, stale(c.due, c.schedule), 1000)
		f.ranUntil(child, c.ended)
		if n := f.trims(true); n != 0 {
			t.Errorf("%s: stopped", name)
		}
		agent.runs(t, child)
	}
	agent.waits(f, child, stale(now.Add(-time.Minute), unread), 1000)
	f.ranUntil(child, now.Add(-71*time.Minute))
	if n := f.trims(true); n != 1 {
		t.Fatalf("stopped %d of one long unused", n)
	}
	note := f.session(child).GetLastTurn().GetNote()
	if !note.GetWakeupsStopped().GetIncomplete() || !strings.Contains(noteText(note), "may be incomplete") {
		t.Fatalf("says %v", note)
	}
}

// muteAgent never says what it runs.
type muteAgent struct{ *gate }

func (muteAgent) Processes(context.Context) (map[string]Process, error) {
	return nil, errors.New("no answer")
}

// An agent that does not say what it runs keeps no other's processes from
// being stopped, nor from being known to have been.
func TestASilentAgentHoldsUpNoOther(t *testing.T) {
	f, agent, child := residentChild(t)
	// They are asked in no order: of so many some come first.
	for i := range 20 {
		f.app.gens.register(Offered{ID: fmt.Sprintf("mute-%d", i), Name: "Mute", Agent: muteAgent{f.agent}}, "")
	}
	agent.waits(f, child, keptProcess(), 1000)
	agent.stopSession = func(id string) error {
		agent.processes.Delete(id)
		return errors.New("cut off")
	}
	if n, err := f.app.trimWaking(f.ctx, 64<<30, true, time.Now()); n != 1 || err == nil {
		t.Fatalf("asked %d, %v", n, err)
	}
	f.stopsDone()
	if !f.stopLeft(child) {
		t.Fatal("nothing to settle")
	}
	if err := f.app.settleWakeStops(f.ctx); err == nil || f.stopLeft(child) {
		t.Fatalf("not settled: %v", err)
	}
}

// A token stops a session with wakeups scheduled, forced or not.
func TestATokenStopsWhatHasWakeupsScheduled(t *testing.T) {
	f, agent, child := residentChild(t)
	_, tok := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	for _, force := range []bool{false, true} {
		agent.waits(f, child, keptProcess(), 1000)
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			return f.app.stopProcess(withToken(f.ctx, tok), state.Call{
				Tx: tx, Peer: keywire.Peer{Key: tokenPeerKey(tok.GetId())},
				Payload: mustMarshal(&apppb.StopSession{SessionId: child, Force: force}),
			})
		}); err != nil {
			t.Fatalf("force %v: %v", force, err)
		}
		f.stopsDone()
		if _, live := agent.processes.Load(child); live {
			t.Fatalf("force %v: still runs", force)
		}
	}
}

// However many are to go for want of room, and get nowhere, the user can
// stop others.
func TestStopsForRoomLeaveTheUserSome(t *testing.T) {
	f := newFixture(t)
	f.stop()
	room := stopAsk{idleOnly: true, wakes: wakesWhy{apppb.WakeupsStopReason_WAKEUPS_STOP_REASON_TOO_MANY, 32}}
	f.app.stopping["stuck"] = room
	for i := range maxStops {
		err := f.app.askStop(fmt.Sprintf("room-%d", i), room)
		if left := i < maxStops/2-1; (err == nil) != left {
			t.Fatalf("after %d: %v", i+1, err)
		}
	}
	for i := range maxStops / 2 {
		if err := f.app.askStop(fmt.Sprintf("user-%d", i), stopAsk{}); err != nil {
			t.Fatalf("the user's: %v", err)
		}
	}
}

func TestAStopForRoomReplacesNoOther(t *testing.T) {
	f := newFixture(t)
	f.stop()
	room := stopAsk{idleOnly: true, wakes: wakesWhy{apppb.WakeupsStopReason_WAKEUPS_STOP_REASON_TOO_MANY, 32}}
	if err := errors.Join(f.app.askStop(sid, stopAsk{}), f.app.askStop(sid, room)); err != nil {
		t.Fatal(err)
	}
	if got := f.app.stopAsks[sid]; got != (stopAsk{}) {
		t.Fatalf("asked %+v", got)
	}
}

func TestHowManyAreKeptForTheirWakeups(t *testing.T) {
	for _, c := range []struct {
		memory       uint64
		others, want int
	}{{0, 0, 32}, {8 << 30, 0, 32}, {64 << 30, 10, 64}, {512 << 30, 0, 112}, {64 << 30, 100, 12}, {64 << 30, 128, 0}} {
		if got := wakingMost(c.memory, c.others); got != c.want {
			t.Errorf("%d GiB beside %d: %d, want %d", c.memory>>30, c.others, got, c.want)
		}
	}
}

// Memory is short only once it was for a while, and never where it cannot
// be read.
func TestMemoryIsShortAfterAWhile(t *testing.T) {
	var m memoryShort
	at := int64(0)
	sample := func(percent uint64) bool {
		at += processesEvery.Milliseconds()
		r := &apppb.MachineResources{SampledMs: at}
		if percent > 0 {
			r.TotalBytes, r.AvailableBytes = proto.Uint64(100<<30), proto.Uint64(percent<<30)
		}
		return m.sample(r)
	}
	got := ""
	for _, percent := range []uint64{9, 9, 50, 9, 9, 9, 9, 11, 0, 0, 0, 0} {
		if sample(percent) {
			got += "x"
		} else {
			got += "-"
		}
	}
	if want := "-----xx-----"; got != want {
		t.Fatalf("short at %s, want %s", got, want)
	}
}

// One due once and long past does not fire any more, and keeps nothing.
func TestAWakeupLongPastIsNotSoon(t *testing.T) {
	now := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	at := func(ago time.Duration, kind apppb.WakeupKind) *apppb.ScheduledWakeup {
		return &apppb.ScheduledWakeup{Kind: kind, DueMs: now.Add(-ago).UnixMilli()}
	}
	self, far := apppb.WakeupKind_WAKEUP_KIND_SELF, at(-time.Hour, 0)
	for name, c := range map[string]struct {
		list []*apppb.ScheduledWakeup
		more int
		want bool
	}{
		"long past":              {list: []*apppb.ScheduledWakeup{at(31*time.Minute, self)}},
		"just past":              {list: []*apppb.ScheduledWakeup{at(29*time.Minute, self)}, want: true},
		"at no known time":       {list: []*apppb.ScheduledWakeup{{Kind: self}}, want: true},
		"one that repeats":       {list: []*apppb.ScheduledWakeup{at(31*time.Minute, apppb.WakeupKind_WAKEUP_KIND_RECURRING)}, want: true},
		"others not listed":      {list: []*apppb.ScheduledWakeup{at(31*time.Minute, self)}, more: 1, want: true},
		"others after a far one": {list: []*apppb.ScheduledWakeup{at(31*time.Minute, self), far}, more: 1},
	} {
		if got := wakesSoon(Process{Wakeups: c.list, MoreWakeups: c.more}, lastRun{from: now.Add(-3 * time.Hour)}, now); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestScheduleSoon(t *testing.T) {
	// A Wednesday.
	now := time.Date(2030, 1, 2, 10, 0, 30, 0, time.Local)
	hourAgo := now.Add(-time.Hour)
	for _, c := range []struct {
		schedule string
		since    time.Time
		want     bool
		// next is when it is due next, empty where it never is.
		next string
	}{
		{"1 10 * * *", hourAgo, true, "2030-01-02 10:01"},
		{"5 10 * * *", hourAgo, false, "2030-01-02 10:05"},
		// Due, but it may be put off.
		{"45 9 * * *", hourAgo, true, "2030-01-03 09:45"},
		{"45 9 * * *", now.Add(-10 * time.Minute), false, "2030-01-03 09:45"},
		{"20 9 * * *", hourAgo, false, "2030-01-03 09:20"},
		{"*/2 * * * *", now, true, "2030-01-02 10:02"},
		{"1 10 * * 1-3", hourAgo, true, "2030-01-02 10:01"},
		{"1 10 * * 4,5", hourAgo, false, "2030-01-03 10:01"},
		{"1 10 * * 7", hourAgo, false, "2030-01-06 10:01"},
		{"1 10 3 * 3", hourAgo, true, "2030-01-02 10:01"},
		{"1 10 3 * *", hourAgo, false, "2030-01-03 10:01"},
		{"1 10 * 2 *", hourAgo, false, "2030-02-01 10:01"},
		{"0 0 29 2 *", hourAgo, false, "2032-02-29 00:00"},
		{"0 0 30 2 *", hourAgo, false, ""},
		{"@daily", hourAgo, true, ""},
		{"61 * * * *", hourAgo, true, ""},
	} {
		if got := scheduleSoon(c.schedule, c.since, now); got != c.want {
			t.Errorf("%q since %s: %v", c.schedule, c.since.Format("15:04"), got)
		}
		next := ""
		if ms := dueMs(&apppb.ScheduledWakeup{Schedule: c.schedule, DueMs: 1}, now); ms != 0 {
			next = time.UnixMilli(ms).Format("2006-01-02 15:04")
		}
		if next != c.next {
			t.Errorf("%q is due %q, want %q", c.schedule, next, c.next)
		}
	}
}
