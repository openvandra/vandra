package claude

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

const forkSource = "0f0f0f0f-0f0f-4f0f-8f0f-0f0f0f0f0f0f"

// forkPointAgent is an Agent whose session forkSource, in cwd, holds the
// transcript lines given, as Claude Code wrote them.
func forkPointAgent(t *testing.T, lines ...string) (*Agent, string) {
	t.Helper()
	a := &Agent{Projects: t.TempDir()}
	cwd := t.TempDir()
	path := a.TranscriptPath(app.SessionRef{Native: forkSource, Cwd: cwd})
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return a, cwd
}

// forkAt asks a whether a copy of forkSource can go on from item at.
func forkAt(a *Agent, cwd, at string) error {
	return a.CheckFork(app.SessionRef{ID: sid, Cwd: cwd, ForkFrom: forkSource, ForkAt: at})
}

// Claude Code resumes a compacted conversation from its compaction: a
// message before it is refused, saying so, and one after it is taken.
func TestAForkBeforeACompactionIsRefused(t *testing.T) {
	a, cwd := forkPointAgent(t,
		`{"type":"user","uuid":"u1","parentUuid":null,"message":{"role":"user","content":"one"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"role":"assistant","content":[{"type":"text","text":"first"}]}}`,
		`{"type":"system","subtype":"compact_boundary","uuid":"b1","parentUuid":null,"logicalParentUuid":"a1","content":"Conversation compacted"}`,
		`{"type":"user","uuid":"s1","parentUuid":"b1","isCompactSummary":true,"message":{"role":"user","content":"A summary."}}`,
		`{"type":"user","uuid":"u2","parentUuid":"s1","message":{"role":"user","content":"two"}}`,
		`{"type":"assistant","uuid":"a2","parentUuid":"u2","message":{"role":"assistant","content":[{"type":"text","text":"second"}]}}`,
	)
	err := forkAt(a, cwd, "a1/0")
	if !errors.Is(err, app.ErrForkPoint) || !strings.Contains(err.Error(), "compacted") {
		t.Fatalf("before the compaction: %v", err)
	}
	if err := forkAt(a, cwd, "a2/0"); err != nil {
		t.Fatalf("after the compaction: %v", err)
	}
}

// A message on a branch the conversation left, as when it was taken back
// in Claude Code itself, is refused; one its latest branch holds is
// taken, whatever subagents and notes were written after it.
func TestAForkOffTheLatestBranchIsRefused(t *testing.T) {
	a, cwd := forkPointAgent(t,
		`{"type":"user","uuid":"u1","parentUuid":null,"message":{"role":"user","content":"one"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"role":"assistant","content":[{"type":"text","text":"first"}]}}`,
		`{"type":"user","uuid":"u2","parentUuid":"a1","message":{"role":"user","content":"two"}}`,
		`{"type":"assistant","uuid":"a2","parentUuid":"u2","message":{"role":"assistant","content":[{"type":"text","text":"left behind"}]}}`,
		`{"type":"user","uuid":"u3","parentUuid":"a1","message":{"role":"user","content":"two, again"}}`,
		`{"type":"assistant","uuid":"a3","parentUuid":"u3","message":{"role":"assistant","content":[{"type":"text","text":"kept"}]}}`,
		`{"type":"assistant","uuid":"x1","parentUuid":"a2","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"a subagent"}]}}`,
		`{"type":"system","subtype":"turn_duration","uuid":"d1","parentUuid":"a3"}`,
		`not a line Claude Code wrote whole`,
	)
	err := forkAt(a, cwd, "a2/0")
	if !errors.Is(err, app.ErrForkPoint) || !strings.Contains(err.Error(), "branch") {
		t.Fatalf("off the latest branch: %v", err)
	}
	for _, at := range []string{"a1/0", "a3/0", "u3"} {
		if err := forkAt(a, cwd, at); err != nil {
			t.Fatalf("%s on the latest branch: %v", at, err)
		}
	}
}

// What names no message of the transcript is refused; a transcript that
// cannot be read is left for Claude Code to judge.
func TestAForkPointMustNameAMessage(t *testing.T) {
	a, cwd := forkPointAgent(t,
		`{"type":"user","uuid":"u1","parentUuid":null,"message":{"role":"user","content":"one"}}`,
	)
	for _, at := range []string{"usage:msg_1", "gone/0"} {
		if err := forkAt(a, cwd, at); !errors.Is(err, app.ErrForkPoint) {
			t.Fatalf("%s: %v", at, err)
		}
	}
	missing := &Agent{Projects: t.TempDir()}
	if err := forkAt(missing, cwd, "u1"); err != nil {
		t.Fatalf("no transcript: %v", err)
	}
}
