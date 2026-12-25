package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func checkArchiveTimeout(t *testing.T, err error) {
	t.Helper()
	var rejection *state.Rejection
	if !errors.As(err, &rejection) || rejection.Code != codeNotIdle || rejection.Message != archiveTimeout {
		t.Fatalf("expected timeout refusal, got %v", err)
	}
}

func TestArchiveMissingStopSupport(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return &archiveWaker{wakes: &wakes{gate: g}} })
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: otherSid, Cwd: t.TempDir()})
	_, err := f.app.archive(f.ctx, &archiveRequest{id: otherSid})
	var rejection *state.Rejection
	if !errors.As(err, &rejection) || rejection.Code != codeNotIdle || !strings.Contains(rejection.Message, "Update the plugin") {
		t.Fatalf("missing plugin upgrade guidance: %v", err)
	}
}

func TestArchiveRootTimeout(t *testing.T) {
	startsProcesses(t)
	f, agent, child := residentChild(t)
	resume := make(chan struct{})
	defer close(resume)
	agent.onStop = func(id string) {
		if id == sidA {
			select {
			case <-resume:
			case <-time.After(15 * time.Second):
			}
		}
	}
	start := time.Now()
	_, err := f.app.archive(f.ctx, &archiveRequest{id: sidA, cascade: true})
	checkArchiveTimeout(t, err)
	if elapsed := time.Since(start); elapsed < 10*time.Second || elapsed >= 15*time.Second {
		t.Fatalf("root stopped waiting after %v", elapsed)
	}
	if _, live := agent.processes.Load(child); !live || f.app.stopBusy(child) || f.session(sidA).Unlisted {
		t.Fatal("refused root affected a child or was archived")
	}
}

func TestArchiveChildTimeout(t *testing.T) {
	startsProcesses(t)
	f, agent, child := residentChild(t)
	sibling := f.startedChild("sibling", 4)
	f.waitIdle(sibling)
	f.eventually("sibling transcript", func() bool {
		_, known := f.app.taskState(sibling)
		return known
	})
	resume := make(chan struct{})
	defer close(resume)
	agent.onStop = func(id string) {
		if id == child {
			select {
			case <-resume:
			case <-time.After(15 * time.Second):
			}
		}
	}
	out, err := f.app.archive(f.ctx, &archiveRequest{id: sidA, cascade: true})
	if err != nil || len(out.Kept) != 1 || out.Kept[0].Id != child || out.Kept[0].Reason != archiveTimeout || !f.app.stopBusy(child) {
		t.Fatalf("expected the blocked child kept during cleanup, got %v, %v", out, err)
	}
	if len(out.Cascaded) != 1 || out.Cascaded[0].Id != sibling || !f.session(sidA).Unlisted || !f.session(sibling).Unlisted || f.session(child).Unlisted {
		t.Fatalf("wrong cascade after timeout: %v", out)
	}
}

// Cancel at the start of cleanup to exercise the same deadline handoff
// without waiting ten seconds for each message interleaving.
func blockedArchive(t *testing.T) (*fixture, *residentAgent, string, func()) {
	t.Helper()
	f, agent, child := residentChild(t)
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	t.Cleanup(release)
	agent.onStop = func(id string) {
		if id == sidA {
			cancel()
			select {
			case <-resume:
			case <-time.After(2 * time.Second):
			}
		}
	}
	_, err := f.app.archive(ctx, &archiveRequest{id: sidA, cascade: true})
	checkArchiveTimeout(t, err)
	if !f.app.stopBusy(sidA) {
		t.Fatal("archive waited for cleanup or released the session early")
	}
	return f, agent, child, release
}

func TestArchiveTimeoutMessages(t *testing.T) {
	f, _, child, release := blockedArchive(t)
	f.send(sidA, "queued")
	f.send(child, "free")
	f.waitIdle(child)
	if !strings.Contains(f.said(child), "You said: free") || !f.app.stopBusy(sidA) {
		t.Fatal("child did not run while the root was blocked")
	}
	release()
	f.waitIdle(sidA)
	if !strings.Contains(f.said(sidA), "You said: queued") {
		t.Fatal("lost the queued message")
	}
}

func TestArchiveLateStopPreservesRestart(t *testing.T) {
	f, agent, _, release := blockedArchive(t)
	before := agent.n.Load()
	f.send(sidA, "restart")
	f.reject(codeNotIdle, "session.archive", &apppb.ArchiveSession{SessionId: sidA, Cascade: true})
	if agent.n.Load() != before {
		t.Fatal("started a new process before the old stop returned")
	}
	release()
	f.waitIdle(sidA)
	if _, live := agent.processes.Load(sidA); !live || agent.n.Load() != before+1 || f.app.stopBusy(sidA) {
		t.Fatal("late cleanup stopped or blocked the restarted process")
	}
}

// CheckArchiveRPC lets the external test inject a plugin without an import cycle.
func CheckArchiveRPC(t *testing.T, plugin ArchiveStopper) {
	t.Helper()
	f, agent, child := residentChild(t)
	agent.stopper = plugin
	ctx, cancel := context.WithTimeout(f.ctx, time.Second)
	defer cancel()
	_, err := f.app.archive(ctx, &archiveRequest{id: child})
	checkArchiveTimeout(t, err)
	if !f.app.stopBusy(child) || f.session(child).Unlisted {
		t.Fatal("archive did not return with the cancelled RPC still pending")
	}
	if err := plugin.StopForArchive(f.ctx, SessionRef{ID: "release"}); err != nil {
		t.Fatal(err)
	}
	f.eventually("delayed RPC released the reservation", func() bool { return !f.app.stopBusy(child) })
	if _, live := agent.processes.Load(child); live {
		t.Fatal("late stop did not finish")
	}
}
