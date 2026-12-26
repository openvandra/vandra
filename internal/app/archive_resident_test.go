package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

type residentAgent struct {
	*caller
	Waker
	processes   sync.Map
	unavailable atomic.Bool
	onStop      func(string)
	stopper     ArchiveStopper
	checkWakes  func(context.Context) error
	stopSession func(string) error
}

func (agent *residentAgent) CheckWakes(ctx context.Context, _ SessionRef) error {
	if agent.checkWakes == nil {
		return nil
	}
	return agent.checkWakes(ctx)
}

func (agent *residentAgent) Turn(ctx context.Context, session SessionRef, prompt Prompt, out Output) error {
	if session.Native == "" {
		session.Native = "n-" + session.ID
		if err := out.Bind(session.Native); err != nil {
			return err
		}
	}
	agent.processes.Store(session.ID, Process{})
	return agent.caller.Turn(ctx, session, prompt, out)
}

func (agent *residentAgent) Processes(context.Context) (map[string]Process, error) {
	if agent.unavailable.Load() {
		return nil, errors.New("process list unavailable")
	}
	rows := map[string]Process{}
	agent.processes.Range(func(id, process any) bool {
		rows[id.(string)] = process.(Process)
		return true
	})
	return rows, nil
}

func (agent *residentAgent) Dormant(_ context.Context, session SessionRef) bool {
	_, live := agent.processes.Load(session.ID)
	return !live && !agent.Awake(session)
}

func (agent *residentAgent) StopForArchive(ctx context.Context, session SessionRef) error {
	if agent.stopper != nil {
		if err := agent.stopper.StopForArchive(ctx, session); err != nil {
			return err
		}
	}
	if agent.onStop != nil {
		agent.onStop(session.ID)
	}
	if agent.Awake(session) {
		return errors.New("woke while stopping")
	}
	agent.processes.Delete(session.ID)
	return nil
}

func (agent *residentAgent) StopSession(_ context.Context, session SessionRef) error {
	if agent.stopSession != nil {
		if err := agent.stopSession(session.ID); err != nil {
			return err
		}
	}
	agent.processes.Delete(session.ID)
	return nil
}

func (agent *residentAgent) StartSession(_ context.Context, session SessionRef) error {
	agent.processes.Store(session.ID, Process{})
	return nil
}

func residentChild(t *testing.T, setup ...func(*App)) (*fixture, *residentAgent, string) {
	agent := &residentAgent{}
	fixture := newFixtureWith(t, func(gateAgent *gate) Agent {
		agent.caller = &caller{gate: gateAgent, hold: make(chan struct{})}
		agent.Waker = &wakes{gate: gateAgent}
		return agent
	}, setup...)
	fixture.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sidA, Cwd: t.TempDir()})
	child := fixture.startedChild("review", 4)
	fixture.waitIdle(child)
	fixture.waitIdle(sidA)
	fixture.eventually("indexed transcripts", func() bool {
		_, childKnown := fixture.app.taskState(child)
		_, parentKnown := fixture.app.taskState(sidA)
		return childKnown && parentKnown
	})
	return fixture, agent, child
}

func TestArchiveResidentChild(t *testing.T) {
	fixture, agent, child := residentChild(t)
	ref := fixture.app.sessionURI(child)
	if got := fixture.call(sidA, "session_archive", map[string]any{"session": ref}); got["status"] != "archived" || !fixture.session(child).Unlisted {
		t.Fatalf("archive: %v", got)
	}
	if _, live := agent.processes.Load(child); live {
		t.Fatal("resident process survived archive")
	}
}

func TestArchiveResidentMonitor(t *testing.T) {
	fixture, agent, child := residentChild(t)
	agent.processes.Store(child, Process{Tasks: true})
	token, _ := fixture.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	if failed, text := fixture.mcpCall(token, "session_archive", map[string]any{"session": child}); !failed || !strings.Contains(text, "not_idle") || !strings.Contains(text, "background") {
		t.Fatalf("monitor refusal: %s", text)
	}
	failed, text := fixture.mcpCall(token, "session_archive", map[string]any{"session": sidA, "cascade": true})
	var answer struct {
		Kept []struct{ ID, Title, Reason string }
	}
	if failed || json.Unmarshal([]byte(text), &answer) != nil || len(answer.Kept) != 1 || answer.Kept[0].ID != child || answer.Kept[0].Title != fixture.session(child).Title || answer.Kept[0].Reason == "" {
		t.Fatalf("kept: %s", text)
	}
	if _, live := agent.processes.Load(child); !live || fixture.session(child).Unlisted {
		t.Fatal("monitor stopped or hidden")
	}
}

func TestArchiveResidentUnknown(t *testing.T) {
	fixture, agent, child := residentChild(t)
	agent.unavailable.Store(true)
	leaf := &apppb.ArchiveLeaf{SessionId: child}
	fixture.reject(codeNotIdle, "session.archiveLeaf", leaf)
	if _, live := agent.processes.Load(child); !live || fixture.session(child).Unlisted {
		t.Fatal("stopped or hid a process with unknown tasks")
	}
	agent.unavailable.Store(false)
	fixture.must("session.archiveReviewed", &apppb.ArchiveReviewed{SessionId: sidA, Descendants: []string{child}})
	if _, live := agent.processes.Load(child); live || !fixture.session(child).Unlisted {
		t.Fatal("reviewed cascade missed a resting child")
	}
}

func TestArchiveResidentInterleaving(t *testing.T) {
	for _, mode := range []string{"message", "wake"} {
		t.Run(mode, func(t *testing.T) {
			fixture, agent, child := residentChild(t)
			called := false
			agent.onStop = func(id string) {
				called = true
				if mode == "message" {
					fixture.send(id, "hold")
					return
				}
				waker := agent.Waker.(*wakes)
				waker.mu.Lock()
				waker.only, waker.awake = id, true
				waker.mu.Unlock()
			}
			fixture.reject(codeNotIdle, "session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: child})
			if !called || fixture.session(child).Unlisted {
				t.Fatal("expected a failed recheck after the stop began")
			}
			if mode == "message" {
				close(agent.hold)
			} else {
				fixture.started("woken")
				fixture.agent.release <- nil
			}
			fixture.waitIdle(child)
		})
	}
}

func TestArchiveResidentPermission(t *testing.T) {
	fixture, agent, child := residentChild(t)
	token, _ := fixture.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: sidA}}, time.Hour)
	failed, text := fixture.mcpCall(token, "session_archive", map[string]any{"session": sidA, "cascade": true})
	if !failed || !strings.Contains(text, "forbidden") || strings.Contains(text, child) {
		t.Fatalf("permission refusal: %s", text)
	}
	fixture.reject(codeHasDescendants, "session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: sidA})
	for _, id := range []string{sidA, child} {
		if _, live := agent.processes.Load(id); !live {
			t.Fatalf("stopped %s before permission and tree checks", id)
		}
	}
}

func TestArchiveCascadeReportsStoppedChildrenWhenRootChanges(t *testing.T) {
	fixture, agent, child := residentChild(t)
	agent.onStop = func(id string) {
		if id != child {
			return
		}
		fixture.send(sidA, "hold")
	}
	token, _ := fixture.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	failed, text := fixture.mcpCall(token, "session_archive", map[string]any{"session": sidA, "cascade": true})
	if !failed || !strings.Contains(text, "Stopped the process for 1 idle child session") {
		t.Fatalf("missing stopped-child explanation: %s", text)
	}
	if fixture.session(child).Unlisted {
		t.Fatal("changed root still archived the child")
	}
	close(agent.hold)
	fixture.waitIdle(sidA)
	fixture.send(child, "continue")
	fixture.waitIdle(child)
	if _, live := agent.processes.Load(child); !live {
		t.Fatal("next message did not restart the child")
	}
}

func TestArchiveAfterForegroundCancellation(t *testing.T) {
	f, agent, child := residentChild(t)
	defer close(agent.hold)
	f.send(child, "hold")
	f.eventually("running turn", func() bool { return f.session(child).State == apppb.SessionState_SESSION_STATE_RUNNING })
	f.must("session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: child, CancelOnly: true})
	f.waitIdle(child)
	f.edit(child, func(s *apppb.Session) {
		s.Subagents = []*apppb.Subagent{{Call: "foreground", State: apppb.SubagentState_SUBAGENT_STATE_RUNNING}}
	})
	f.must("session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: child})
}

func TestArchiveDormantWithStaleBackground(t *testing.T) {
	f, agent, child := residentChild(t)
	agent.processes.Delete(child)
	f.edit(child, func(s *apppb.Session) {
		s.Background = []*apppb.BackgroundTask{{Task: "old"}}
		s.Subagents = []*apppb.Subagent{{State: apppb.SubagentState_SUBAGENT_STATE_RUNNING}}
	})
	f.must("session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: child})
}

func TestArchiveDormantWithoutTaskIndex(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return &archiveWaker{wakes: &wakes{gate: g}} })
	create(f)
	if _, known := f.app.taskState(sid); known {
		t.Fatal("expected a new session without a transcript")
	}
	f.must("session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: sid})
}

func TestArchiveDuringAgentDiscovery(t *testing.T) {
	entered := make(chan struct{})
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	f, _ := newManagedWith(t, func(m *manager, machine *fakeMachine) {
		machine.install("alpha", "1111111111111111", "first")
		once := sync.OnceFunc(func() { close(entered) })
		m.launch = func(ctx context.Context, _ AgentLaunch) (Agent, error) {
			once()
			select {
			case <-resume:
			case <-ctx.Done():
			}
			return nil, errors.New("failed to load")
		}
	})
	create(f)
	f.edit(sid, func(s *apppb.Session) { s.Agent = "alpha" })
	select {
	case <-entered:
	case <-f.ctx.Done():
		t.Fatal("agent launch never started")
	}
	command := &apppb.ArchiveSession{SessionId: sid}
	f.reject(codeNotIdle, "session.archive", command)
	release()
	f.eventually("archive after failed discovery", func() bool { return f.do("session.archive", command) == nil })
}

func TestArchiveUninstalledAgent(t *testing.T) {
	f, _ := newManaged(t)
	create(f)
	f.edit(sid, func(s *apppb.Session) { s.Agent = "removed" })
	f.eventually("archive uninstalled agent", func() bool {
		return f.do("session.archive", &apppb.ArchiveSession{SessionId: sid}) == nil
	})
}
