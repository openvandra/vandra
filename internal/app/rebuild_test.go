package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// removedWorktree makes a repository with an agent's worktree on branch
// topic at <repo>/.claude/worktrees/agent-x, then removes the worktree, and
// lists a past session that ran in it on branch. It opens the session to
// read.
//
// Its git runs take most of the default fixture life under a full run:
// the tests that call it start with startsProcesses.
func removedWorktree(t *testing.T, f *fixture, branch string) (main, cwd string) {
	t.Helper()
	main = worktreeRepo(t)
	cwd = filepath.Join(main, ".claude", "worktrees", "agent-x")
	runWorktreeGit(t, main, "worktree", "add", "-b", "topic", cwd)
	runWorktreeGit(t, main, "worktree", "remove", cwd)
	if err := f.agent.write(SessionRef{Native: "old"}, "user", "u0", "before"); err != nil {
		t.Fatal(err)
	}
	f.agent.setHistory([]Past{{Native: "old", Cwd: cwd, Title: "before", Updated: time.UnixMilli(1000), Branch: branch}}, nil)
	f.must("project.refreshHistory", &apppb.RefreshHistory{})
	f.waitPast("gate:old", func(p *apppb.PastSession) bool { return p.GetRemoved() })
	f.must("session.create", &apppb.CreateSession{Id: sid, From: "gate:old", View: true})
	return main, cwd
}

func TestAPastSessionWhoseDirectoryIsGoneOpensToRead(t *testing.T) {
	startsProcesses(t)
	f := newFixture(t)
	removedWorktree(t, f, "topic")
	if s := f.session(sid); !s.GetRemoved() {
		t.Fatalf("not marked removed: %v", s)
	}
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: "sessionbbbbbbbbbbbbbbbbbbb", From: "gate:old", Fork: true})
}

func TestASendRebuildsTheRemovedWorktreeInPlace(t *testing.T) {
	startsProcesses(t)
	for _, tc := range []struct {
		name, branch, want string
		prepare            func(t *testing.T, main string)
	}{
		{"branch kept", "topic", "topic", nil},
		{"branch gone", "topic", "topic", func(t *testing.T, main string) { runWorktreeGit(t, main, "branch", "-D", "topic") }},
		{"no branch", "", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			main, cwd := removedWorktree(t, f, tc.branch)
			if tc.prepare != nil {
				tc.prepare(t, main)
			}
			f.must("session.send", send("go on"))
			f.started("go on")
			if got := runWorktreeGit(t, cwd, "branch", "--show-current"); got != tc.want {
				t.Fatalf("branch %q, want %q", got, tc.want)
			}
			f.agent.release <- nil
			f.waitIdle(sid)
			if s := f.session(sid); s.GetRemoved() || s.GetCwd() != cwd || f.lastTurn(sid) != "TURN_STATUS_COMPLETED" {
				t.Fatalf("session %v", s)
			}
		})
	}
}

func TestAFailedRebuildFailsTheTurnBeforeTheAgent(t *testing.T) {
	startsProcesses(t)
	for _, tc := range []struct {
		name, branch string
		prepare      func(t *testing.T, main, cwd string)
	}{
		{"path exists", "topic", func(t *testing.T, _, cwd string) {
			if err := os.WriteFile(cwd, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"invalid branch", "bad..name", nil},
		{"option as branch", "--orphan", nil},
		{"no repository", "topic", func(t *testing.T, main, _ string) {
			if err := os.RemoveAll(filepath.Join(main, ".git")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			main, cwd := removedWorktree(t, f, tc.branch)
			if tc.prepare != nil {
				tc.prepare(t, main, cwd)
			}
			f.must("session.send", send("go on"))
			f.waitIdle(sid)
			if got := f.lastTurn(sid); !strings.HasPrefix(got, "TURN_STATUS_FAILEDthe session's directory could not be rebuilt: ") {
				t.Fatalf("last turn %s", got)
			}
			// The message stays with the failed turn.
			r := &apppb.Turn{}
			if err := proto.Unmarshal(f.rows(turnsOf(sid))[turnID(1)], r); err != nil || r.GetPrompt() != "go on" {
				t.Fatalf("turn %v: %v", r, err)
			}
			if n := f.agent.replies.Load(); n != 0 {
				t.Fatalf("the agent ran %d turns", n)
			}
			if s := f.session(sid); !s.GetRemoved() || s.GetCwd() != cwd {
				t.Fatalf("session %v", s)
			}
			if st, err := os.Lstat(cwd); err == nil && st.IsDir() {
				t.Fatal("a directory was made")
			}
		})
	}
}
