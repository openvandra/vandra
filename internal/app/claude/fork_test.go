package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

const otherSid = "secondaaaaaaaaaaaaaaaaaaaa"

func TestNewSessionBindsItsID(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	if len(h.bound) != 1 || h.bound[0] != native(app.SessionRef{ID: sid}) {
		t.Fatalf("bound %q", h.bound)
	}
	h.ref.Native = h.bound[0]
	if _, err := h.turn(ctx(t), "two"); err != nil || len(h.bound) != 1 {
		t.Fatalf("second turn: %v, bound %q", err, h.bound)
	}
}

func TestForkCopiesTheOriginal(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	original := app.SessionRef{ID: sid, Cwd: h.ref.Cwd, Native: native(app.SessionRef{ID: sid})}
	h.ref = app.SessionRef{ID: otherSid, Cwd: original.Cwd, ForkFrom: original.Native}
	if _, err := h.turn(ctx(t), "two"); err != nil {
		t.Fatal(err)
	}
	if len(h.bound) != 2 || h.bound[1] != native(app.SessionRef{ID: otherSid}) {
		t.Fatalf("bound %q", h.bound)
	}
	log := h.logLines()
	if want := "--resume=" + original.Native + " --fork-session --session-id=" + native(app.SessionRef{ID: otherSid}); !strings.HasSuffix(log[1], want) {
		t.Fatalf("launched %q, want %q", log[1], want)
	}
	h.ref.Native = h.bound[1]
	fork := strings.Join(h.transcript(), "|")
	if !strings.HasPrefix(fork, "user:one|") || !strings.Contains(fork, "|user:two|") {
		t.Fatalf("fork %q", fork)
	}
	if orig := strings.Join(h.transcriptOf(original), "|"); strings.Contains(orig, "two") {
		t.Fatalf("original changed: %q", orig)
	}

	// After a restart the fork resumes as itself.
	h.agent.Close()
	h.agent = &Agent{Command: h.agent.Command, Projects: h.agent.Projects}
	if _, err := h.turn(ctx(t), "three"); err != nil {
		t.Fatal(err)
	}
	if log := h.logLines(); !strings.HasSuffix(log[2], "--resume="+native(app.SessionRef{ID: otherSid})) {
		t.Fatalf("relaunched %q", log[2])
	}
}

// A working directory reached through a symlink still finds the session's
// transcript, which Claude Code keeps under the real path.
func TestSymlinkedWorkingDirectory(t *testing.T) {
	h := newHarness(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(h.ref.Cwd, link); err != nil {
		t.Fatal(err)
	}
	h.ref.Cwd = link
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	h.agent.Close()
	h.agent = &Agent{Command: h.agent.Command, Projects: h.agent.Projects}
	if _, err := h.turn(ctx(t), "two"); err != nil {
		t.Fatal(err)
	}
	if log := h.logLines(); !strings.HasSuffix(log[1], "--resume="+native(app.SessionRef{ID: sid})) {
		t.Fatalf("relaunched %q", log[1])
	}
	if tr := strings.Join(h.transcript(), "|"); !strings.Contains(tr, "user:one|") || !strings.Contains(tr, "|user:two") {
		t.Fatalf("transcript %q", tr)
	}
}

func TestResumeSessionStartedElsewhere(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	h.agent.Close()
	// Another Vandra session continuing the same Claude Code session.
	h.agent = &Agent{Command: h.agent.Command, Projects: h.agent.Projects}
	h.ref = app.SessionRef{ID: otherSid, Cwd: h.ref.Cwd, Native: native(app.SessionRef{ID: sid})}
	if _, err := h.turn(ctx(t), "two"); err != nil {
		t.Fatal(err)
	}
	if len(h.bound) != 1 {
		t.Fatalf("bound %q", h.bound)
	}
	if log := h.logLines(); !strings.HasSuffix(log[1], "--resume="+native(app.SessionRef{ID: sid})) {
		t.Fatalf("launched %q", log[1])
	}
	if tr := strings.Join(h.transcript(), "|"); !strings.HasPrefix(tr, "user:one|") || !strings.Contains(tr, "|user:two|") {
		t.Fatalf("transcript %q", tr)
	}
}

func TestForkAtAnItemKeepsTheTranscriptThroughItsEntry(t *testing.T) {
	h := newHarness(t)
	for _, prompt := range []string{"one", "two"} {
		if _, err := h.turn(ctx(t), prompt); err != nil {
			t.Fatal(err)
		}
	}
	// The first turn's last item, as a reader picks it.
	var at string
	for _, line := range h.transcript() {
		if line == "user:two" {
			break
		}
		if kind, rest, _ := strings.Cut(line, ":"); kind != "user" && kind != "usage" {
			at, _, _ = strings.Cut(rest, ":")
		}
	}
	if at == "" {
		t.Fatalf("no item in the first turn: %q", h.transcript())
	}
	original := app.SessionRef{ID: sid, Cwd: h.ref.Cwd, Native: native(app.SessionRef{ID: sid})}
	h.ref = app.SessionRef{ID: otherSid, Cwd: original.Cwd, ForkFrom: original.Native, ForkAt: at}
	if _, err := h.turn(ctx(t), "three"); err != nil {
		t.Fatal(err)
	}
	entry, _, _ := strings.Cut(at, "/")
	if log := h.logLines(); !strings.HasSuffix(log[len(log)-1], "--fork-session --session-id="+native(app.SessionRef{ID: otherSid})+" --resume-session-at="+entry) {
		t.Fatalf("launched %q", log[len(log)-1])
	}
	h.ref = app.SessionRef{ID: otherSid, Cwd: original.Cwd, Native: h.bound[len(h.bound)-1]}
	fork := strings.Join(h.transcript(), "|")
	if !strings.HasPrefix(fork, "user:one|") || strings.Contains(fork, "user:two") || !strings.Contains(fork, "|user:three") {
		t.Fatalf("fork %q", fork)
	}
}

func TestForkAtWhatNoEntryIsFails(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	boundBefore := len(h.bound)
	h.ref = app.SessionRef{ID: otherSid, Cwd: h.ref.Cwd, ForkFrom: native(app.SessionRef{ID: sid}), ForkAt: "usage:msg_1"}
	if _, err := h.turn(ctx(t), "two"); err == nil || !strings.Contains(err.Error(), "fork at") {
		t.Fatalf("turn: %v", err)
	}
	if len(h.bound) != boundBefore {
		t.Fatalf("bound changed after failed fork: %q", h.bound)
	}
}

// A session that entered a worktree has its transcript in the worktree's
// folder: it is still read, and resumed rather than begun again.
func TestResumeTranscriptMovedToAnotherFolder(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	h.agent.Close()
	from := h.agent.TranscriptPath(h.ref)
	to := filepath.Join(h.agent.Projects, projectFolder("/elsewhere/worktree"), filepath.Base(from))
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	h.agent = &Agent{Command: h.agent.Command, Projects: h.agent.Projects}
	if _, err := h.turn(ctx(t), "two"); err != nil {
		t.Fatal(err)
	}
	if log := h.logLines(); !strings.HasSuffix(log[1], "--resume="+native(h.ref)) {
		t.Fatalf("launched %q", log[1])
	}
	if tr := strings.Join(h.transcript(), "|"); !strings.HasPrefix(tr, "user:one|") || !strings.Contains(tr, "|user:two|") {
		t.Fatalf("transcript %q", tr)
	}
}

// A session taken back continues a copy of its own under a new id, each
// time anew, and a new session if nothing is kept.
func TestRewoundSessionStartsUnderANewID(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	first := h.bound[0]
	h.ref = app.SessionRef{ID: sid, Cwd: h.ref.Cwd, ForkFrom: first, Rewinds: 1}
	if _, err := h.turn(ctx(t), "two"); err != nil {
		t.Fatal(err)
	}
	copied := native(h.ref)
	if len(h.bound) != 2 || h.bound[1] != copied || copied == first {
		t.Fatalf("bound %q", h.bound)
	}
	if want := "--resume=" + first + " --fork-session --session-id=" + copied; !strings.HasSuffix(h.logLines()[1], want) {
		t.Fatalf("launched %q, want %q", h.logLines()[1], want)
	}
	if orig := strings.Join(h.transcriptOf(app.SessionRef{ID: sid, Cwd: h.ref.Cwd, Native: first}), "|"); strings.Contains(orig, "two") {
		t.Fatalf("original changed: %q", orig)
	}

	h.ref = app.SessionRef{ID: sid, Cwd: h.ref.Cwd, Rewinds: 2}
	if _, err := h.turn(ctx(t), "three"); err != nil {
		t.Fatal(err)
	}
	fresh := native(h.ref)
	if len(h.bound) != 3 || h.bound[2] != fresh || fresh == first || fresh == copied {
		t.Fatalf("bound %q, fresh %q, launched %q", h.bound, fresh, h.logLines())
	}
	h.ref.Native = fresh
	if got := strings.Join(h.transcript(), "|"); strings.Contains(got, "one") || !strings.Contains(got, "user:three") {
		t.Fatalf("started over with %q", got)
	}
}
