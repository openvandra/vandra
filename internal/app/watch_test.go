package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/testwait"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

func waitForWatch(t *testing.T, ctx context.Context, ready func() bool) {
	t.Helper()
	for !ready() {
		if ctx.Err() != nil {
			t.Fatal("the watch did not settle")
		}
		time.Sleep(time.Millisecond)
	}
}

func findWatchWake(f *fixture, session, want string) bool {
	for _, line := range f.items(session) {
		if strings.HasPrefix(line, "user:<vandra-watch ") && strings.Contains(line, want) {
			return true
		}
	}
	return false
}

func TestTimerWatchSurvivesRestartAndWakesOnce(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.must("session.watch", &apppb.WatchSession{
		SessionId: sidA, Name: "Timer", Hold: true,
		Source: &apppb.WatchSession_Timer{Timer: &apppb.WatchTimer{AtMs: time.Now().Add(300 * time.Millisecond).UnixMilli()}},
	})
	f.stop()
	f.restart()
	waitForWatch(t, f.ctx, func() bool {
		return findWatchWake(f, sidA, `name="Timer" reason="matched"`)
	})
	f.waitIdle(sidA)
	s := f.session(sidA)
	if s.Turns != 1 || len(s.Watches) != 0 || f.session(sidB).Turns != 0 {
		t.Fatalf("timer did not end after waking its own session: %v", s)
	}
}

func waitFixture(t *testing.T, finish string, setup ...func(*App)) (*fixture, string, func() []int) {
	t.Helper()
	shell, groups := testwait.Shell(t, finish)
	f, _ := newMessagingFixture(t, append(setup, watchHolds(t))...)
	return f, shell, groups
}

// watchHolds gives an App somewhere to hold the commands of its watches.
// Call it before the fixture starts: the Node stops before the sweep, so
// even a wait still starting at Fatal has a holder we can kill and forget.
// A normal stop preserves waits.
func watchHolds(t *testing.T) func(*App) {
	t.Helper()
	holds, err := os.MkdirTemp("", "vw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer func() { _ = os.RemoveAll(holds) }()
		a := &App{TerminalHolds: holds}
		a.sweepWatchHolders(context.Background(), nil, nil, time.Now().Add(time.Second))
	})
	return func(a *App) { a.TerminalHolds = holds }
}

func TestWaitWatchReattachesToTheSameCommandAndExit(t *testing.T) {
	f, wait, _ := waitFixture(t, "released")
	holds := f.app.TerminalHolds
	cwd := f.session(sidA).Cwd
	args, err := json.Marshal(map[string]any{
		"name": "Held check", "attention": "Release the check", "hold": true,
		"command": map[string]any{"mode": "wait", "first_output_s": 2, "shell": "printf 'before\n'; " + wait + "printf 'after\n' >&2; exit 7"},
	})
	if err != nil {
		t.Fatal(err)
	}
	consents := 0
	out, err := f.app.watchTool(f.ctx, sidA, func(_ context.Context, r *apppb.Request) (Answer, error) {
		consents++
		p := r.GetPermission()
		if !p.GetNode() || p.GetInputTruncated() || !strings.Contains(p.GetInput(), cwd) ||
			!strings.Contains(p.GetInput(), "interval_seconds") || !strings.Contains(p.GetInput(), "expires_at") ||
			!strings.Contains(p.GetInput(), "exit 7") {
			t.Fatalf("consent does not describe the command: %v", p)
		}
		return Answer{Option: consentAllow}, nil
	}, args)
	if err != nil || !strings.Contains(out, `"first_output":"before"`) || consents != 1 {
		t.Fatalf("first output and consent: %s, %v, %d", out, err, consents)
	}
	f.stop()
	if err := os.WriteFile(filepath.Join(cwd, "released"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.app = New(f.offered)
	f.app.TerminalHolds = holds
	f.srv = openState(f.app, f.store)
	f.start()

	waitForWatch(t, f.ctx, func() bool { return findWatchWake(f, sidA, `exit="7"`) })
	if !findWatchWake(f, sidA, "before after") {
		t.Fatalf("combined command output was not replayed: %v", f.items(sidA))
	}
	f.waitIdle(sidA)
	if s := f.session(sidA); len(s.Watches) != 0 || s.Turns != 1 {
		t.Fatalf("held command woke again: %v", s)
	}
}

func TestPollConditionsAndCoalescing(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.send(sidA, "hold")
	id := uri.NewID().String()
	err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sidA)
		if err != nil {
			return err
		}
		now := time.Now()
		w := &sessionWatch{ID: id, Session: s.Id, Name: "CI", Mode: "poll", Every: time.Hour, MaxFires: 4, Until: "change", Created: now}
		nonzero := int32(7)
		ok := int32(0)
		exit := watchResult{reason: "exited", exit: &nonzero}
		for _, tc := range []struct {
			until string
			want  string
			run   watchResult
		}{
			{"success", "", exit}, {"success", "matched", watchResult{exit: &ok}},
			{"exit", "exited", exit}, {"change", "", exit},
		} {
			w.Until = tc.until
			if got := pollWatchReason(w, tc.run); got != tc.want {
				t.Fatalf("%s: %q, want %q", tc.until, got, tc.want)
			}
		}
		w.Until = "change"
		if _, err := f.app.recordWatchResult(tx, s, w, now, exit); err != nil {
			return err
		}
		if w.Pending != 0 {
			t.Fatal("a baseline output counted as a change")
		}
		for i, text := range []string{"old output", "new output"} {
			r := watchResult{reason: "exited", exit: &nonzero, hash: [32]byte{byte(i + 1)}, text: text}
			if _, err := f.app.recordWatchResult(tx, s, w, now, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	queued := f.queue(sidA)
	if len(queued) != 1 || queued[0].GetWatch().GetId() != id || queued[0].GetWatch().GetOutput() != "new output" || !strings.Contains(queued[0].Text, "new output") ||
		strings.Contains(queued[0].Text, "old output") || useOf(queued[0]) != apppb.AgentUse_AGENT_USE_SCHEDULED {
		t.Fatalf("wakes were not coalesced: %v", queued)
	}
}

func TestWatchSecretsAreScopedConsumedAndRedacted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test command uses sh")
	}
	f := newSecretFixture(t)
	card := f.askSecret(map[string]string{"label": "Synthetic credential", "reason": "test output", "delivery": "ref"})
	if !card.GetSecret().GetReference() {
		t.Fatal("secret request does not say it will issue a reference")
	}
	if err := f.giveSecret(keywire.Peer{Role: keywire.RoleMember}, card.Id, map[string]string{"value": secretPass}); err != nil {
		t.Fatal(err)
	}
	f.waitIdle(sidA)
	ref := f.secretResult()
	if ref.Ref == "" || ref.File != "" || strings.Contains(f.said(sidA), secretPass) {
		t.Fatalf("bad reference response: %+v", ref)
	}
	command := &apppb.WatchCommand{Shell: "printf '%s' \"$EXAMPLE\"; exit 7", Until: "exit", SecretEnv: map[string]string{"EXAMPLE": ref.Ref}}
	spec := &apppb.WatchSession{SessionId: sidB, Name: "Secret check", Source: &apppb.WatchSession_Command{Command: command}}
	f.reject("not_found", "session.watch", spec)
	spec.SessionId = sidA
	f.must("session.watch", spec)
	f.reject("not_found", "session.watch", spec)
	waitForWatch(t, f.ctx, func() bool { return findWatchWake(f, sidA, "[secret EXAMPLE]") })
	if items := strings.Join(f.items(sidA), "\n"); !strings.Contains(items, `exit="7"`) || strings.Contains(items, secretPass) {
		t.Fatalf("bad exit or secret reached transcript: %s", items)
	}
}

func TestWatchScopeBoundAndArchive(t *testing.T) {
	f, _ := newMessagingFixture(t)
	timer := &apppb.WatchSession_Timer{Timer: &apppb.WatchTimer{AtMs: time.Now().Add(time.Hour).UnixMilli()}}
	f.app.watchLimit = 8
	for range f.app.watchLimit {
		f.must("session.watch", &apppb.WatchSession{SessionId: sidA, Name: "Timer", Source: timer})
	}
	f.reject("full", "session.watch", &apppb.WatchSession{SessionId: sidA, Name: "Timer", Source: timer})
	id := f.session(sidA).Watches[0].Id
	f.reject("not_found", "session.unwatch", &apppb.UnwatchSession{SessionId: sidB, Id: id})
	if _, err := f.app.watchesTool(f.ctx, sidB, json.RawMessage(`{"session_id":"`+sidA+`"}`)); rejected(err) != "invalid" {
		t.Fatalf("an agent listed another session's watches: %v", err)
	}
	f.must("session.unwatch", &apppb.UnwatchSession{SessionId: sidA, Id: id})
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sidA})
	if s := f.session(sidA); len(s.Watches) != 0 || !s.Unlisted {
		t.Fatalf("archive retained a watch: %v", s)
	}
}

func TestWatchOutputNeverLeaksCutOrOverlappingSecrets(t *testing.T) {
	o := &watchOutput{
		buffer:  []byte("ending visible abcdef and beg"),
		secrets: map[string]string{"FIRST": "abcde", "SECOND": "cdef", "CUT": "beginning", "LEFT": "head-ending"},
		clipped: true,
	}
	text, _ := o.output(true)
	if strings.Contains(text, "ending") || strings.Contains(text, "abc") ||
		strings.Contains(text, "cdef") || strings.Contains(text, "beg") || !strings.Contains(text, "visible") {
		t.Fatalf("redaction exposed a cut value: %q", text)
	}
}

func TestWatchWakeVectors(t *testing.T) {
	b, err := os.ReadFile("../../testdata/vectors/messages/watches.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Text   string
		Name   string
		Reason string
		Exit   *int32
		Output string
		End    bool
	}
	if err := json.Unmarshal(b, &vectors); err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`watch-output-[a-z2-7]{26}`)
	for _, v := range vectors {
		w := &sessionWatch{ID: sidA, Name: v.Name, LastResult: v.Reason, LastExit: v.Exit, MaxFires: 1, Fires: 1, End: v.End}
		got := re.ReplaceAllString(watchText(w, v.Output, time.Time{}, time.Time{}), "watch-output-"+sidB)
		if got != v.Text {
			t.Errorf("wake %q, want %q", got, v.Text)
		}
	}
}

type readOnlyWatchAgent struct{ *gate }

func (a readOnlyWatchAgent) Permissions() []*apppb.PermissionLevel {
	return []*apppb.PermissionLevel{{Id: "read", Risk: apppb.PermissionRisk_PERMISSION_RISK_READ_ONLY}}
}

func TestCommandWatchRefusesReadOnlyAgentBeforeConsent(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return readOnlyWatchAgent{g} })
	create(f)
	command := json.RawMessage(`{"name":"No command","command":{"argv":["echo","test"]}}`)
	_, err := f.app.watchTool(f.ctx, sid, func(context.Context, *apppb.Request) (Answer, error) {
		t.Fatal("read-only agent was offered command consent")
		return Answer{}, nil
	}, command)
	if rejected(err) != "forbidden" || len(f.session(sid).Watches) != 0 {
		t.Fatalf("read-only command watch: %v", err)
	}
}

func TestCancellingWatchStopsItsProcessGroupWithoutWaking(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test command uses sh")
	}
	holds, err := os.MkdirTemp("", "vw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(holds) })
	f, _ := newMessagingFixture(t, func(a *App) { a.TerminalHolds = holds })
	cwd := f.session(sidA).Cwd
	f.must("session.watch", &apppb.WatchSession{
		SessionId: sidA, Name: "Cancellable",
		Source: &apppb.WatchSession_Command{Command: &apppb.WatchCommand{
			Mode: "wait", Shell: "(sleep 0.6; touch leaked) & touch ready; wait",
		}},
	})
	id := f.session(sidA).Watches[0].Id
	waitForWatch(t, f.ctx, func() bool { _, err := os.Stat(filepath.Join(cwd, "ready")); return err == nil })
	f.must("session.unwatch", &apppb.UnwatchSession{SessionId: sidA, Id: id})
	waitForWatch(t, f.ctx, func() bool { _, err := os.Stat(f.app.watchSocket(id)); return os.IsNotExist(err) })
	time.Sleep(650 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(cwd, "leaked")); !os.IsNotExist(err) {
		t.Fatalf("child process was left running: %v", err)
	}
	if s := f.session(sidA); s.Turns != 0 || len(s.Watches) != 0 {
		t.Fatalf("cancelling the watch started a wake or kept the watch: %v", s)
	}
}

func fillWaitSlots(t *testing.T) (*fixture, []int) {
	f, wait, groups := waitFixture(t, "release-waits")
	for i := range watchWaits {
		f.must("session.watch", &apppb.WatchSession{
			SessionId: sidA, Name: fmt.Sprintf("Wait %d", i),
			Source: &apppb.WatchSession_Command{Command: &apppb.WatchCommand{
				Mode: "wait", Shell: wait,
			}},
		})
	}
	waitForWatch(t, f.ctx, func() bool {
		if len(groups()) != watchWaits {
			return false
		}
		for _, w := range f.session(sidA).Watches {
			if _, err := os.Stat(f.app.watchSocket(w.Id)); err != nil || !w.Running {
				return false
			}
		}
		return true
	})
	return f, groups()
}

func TestCommandWatchRunsWithAllWaitSlotsFull(t *testing.T) {
	f, groups := fillWaitSlots(t)
	f.must("session.watch", &apppb.WatchSession{
		SessionId: sidB, Name: "Short check",
		Source: &apppb.WatchSession_Command{Command: &apppb.WatchCommand{Argv: []string{"printf", "checked"}}},
	})
	waitForWatch(t, f.ctx, func() bool { return findWatchWake(f, sidB, "checked") })
	if s := f.session(sidA); len(s.Watches) != watchWaits || s.Turns != 0 {
		t.Fatalf("the poll succeeded only after a wait ended: %v", s)
	}
	waits := f.session(sidA).Watches
	for _, w := range waits {
		f.must("session.unwatch", &apppb.UnwatchSession{SessionId: sidA, Id: w.Id})
	}
	waitForWatch(t, f.ctx, func() bool {
		for _, w := range waits {
			if _, err := os.Stat(f.app.watchSocket(w.Id)); !os.IsNotExist(err) {
				return false
			}
		}
		return true
	})
	testwait.CheckGone(t, groups)
}

func TestCancellingFirstOutputRemovesWatchAndSecret(t *testing.T) {
	dir := t.TempDir()
	f, wait, _ := waitFixture(t, "release-wait", func(a *App) { a.Secrets = dir })
	card := f.askSecret(map[string]string{"label": "Synthetic credential", "reason": "cancel test", "delivery": "ref"})
	if err := f.giveSecret(keywire.Peer{Role: keywire.RoleMember}, card.Id, map[string]string{"value": secretPass}); err != nil {
		t.Fatal(err)
	}
	f.waitIdle(sidA)
	ref := f.secretResult().Ref
	args, err := json.Marshal(map[string]any{
		"name": "Wait for first output",
		"command": map[string]any{
			"mode": "wait", "first_output_s": 30,
			"shell":      "touch watch-started; " + wait,
			"secret_env": map[string]string{"SYNTHETIC": ref},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cwd := f.session(sidA).Cwd
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := f.app.watchTool(ctx, sidA, func(context.Context, *apppb.Request) (Answer, error) {
			return Answer{Option: consentAllow}, nil
		}, args)
		done <- err
	}()
	waitForWatch(t, f.ctx, func() bool { _, err := os.Stat(filepath.Join(cwd, "watch-started")); return err == nil })
	id := f.session(sidA).Watches[0].Id
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled watch creation returned %v", err)
		}
	case <-f.ctx.Done():
		t.Fatal("watch creation did not end after cancellation")
	}
	waitForWatch(t, f.ctx, func() bool {
		_, socketErr := os.Stat(f.app.watchSocket(id))
		_, secretErr := os.Stat(filepath.Join(f.app.watchSecretDir(), id))
		return os.IsNotExist(socketErr) && os.IsNotExist(secretErr)
	})
	if s := f.session(sidA); len(s.Watches) != 0 || s.Turns != 1 {
		t.Fatalf("a watch or wake survived the cancelled tool call: %v", s)
	}
	if _, err := os.Stat(f.app.secretPath(sidA, card.Id, "value")); !os.IsNotExist(err) {
		t.Fatalf("the consumed original was kept: %v", err)
	}
}

func TestWatchAttentionHasANodeWideCooldown(t *testing.T) {
	f, _ := newMessagingFixture(t)
	_, start := f.feed(nil)
	at := time.Now()
	err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		for i, id := range []string{sidA, sidB, sidB} {
			s, err := loadSession(tx, id)
			if err != nil {
				return err
			}
			if err := announceWatchAttention(tx, s, id, at.Add(time.Duration(i)*watchAttentionGap/2)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	events, _ := f.feed(&start.Cursor)
	if len(events) != 2 || events[0].GetWatchAttention().GetAttention() != sidA ||
		events[1].GetWatchAttention().GetAttention() != sidB {
		t.Fatalf("unexpected attention events: %v", types(events))
	}
}
