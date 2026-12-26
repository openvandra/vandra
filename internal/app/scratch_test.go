package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const other = "bbbbbbbbbbbbbbbbbbbbbbbbba"

func TestSessionInNoProjectGetsADirectoryOfItsOwn(t *testing.T) {
	f := newScratchFixture(t, t.TempDir())
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Title: "Plan the 0.2 release"})
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: other, Title: "Plan the 0.2 release!"})
	a, b := f.session(sid), f.session(other)
	day := filepath.Join(f.app.Scratch, time.UnixMilli(a.GetCreatedMs()).Format(time.DateOnly))
	for _, s := range []*apppb.Session{a, b} {
		name := filepath.Base(s.GetCwd())
		if !s.GetScratch() || filepath.Dir(s.GetCwd()) != day || len(name) != scratchLen || strings.Trim(name, scratchAlphabet) != "" {
			t.Fatalf("session in %q, scratch %v", s.GetCwd(), s.GetScratch())
		}
	}
	// Two of the same title are kept apart.
	if a.GetCwd() == b.GetCwd() {
		t.Fatalf("both in %q", a.GetCwd())
	}
	if st, err := os.Stat(a.GetCwd()); err != nil || !st.IsDir() {
		t.Fatalf("no directory: %v", err)
	}
	// A project's session is not marked, even beside the scratch directories.
	for i, cwd := range []string{f.app.Scratch, day} {
		id := []string{"ccccccccccccccccccccccccca", "ccccccccccccccccccccccccce"}[i]
		f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: id, Cwd: cwd})
		if f.session(id).GetScratch() {
			t.Fatalf("%q is marked as a session's own directory", cwd)
		}
	}
}

func TestRejectedSessionLeavesNoDirectory(t *testing.T) {
	f := newScratchFixture(t, t.TempDir())
	f.reject("unavailable", "session.create", &apppb.CreateSession{Agent: "nobody", Id: sid})
	if entries, _ := os.ReadDir(f.app.Scratch); len(entries) != 0 {
		t.Fatalf("left %v", entries)
	}
}

func TestNoProjectNeedsAScratchDirectory(t *testing.T) {
	f := newFixture(t)
	f.reject("invalid", "session.create", &apppb.CreateSession{Agent: "gate", Id: sid})
}

// Sessions in no project are made where a client chose; those made before
// stay where they are and are still the Node's own.
func TestScratchPlaceMovesWhereNewOnesGo(t *testing.T) {
	f := newScratchFixture(t, realDir(t.TempDir()))
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Title: "before"})
	before := f.session(sid).GetCwd()

	for _, bad := range []string{"", "relative", filepath.Join(t.TempDir(), "missing"), f.app.Scratch + "/"} {
		f.reject("invalid", "node.setScratch", &apppb.SetScratch{Path: bad})
	}
	chosen := realDir(t.TempDir())
	f.must("node.setScratch", &apppb.SetScratch{Path: chosen})
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: other, Title: "after"})
	if got := f.session(other).GetCwd(); !strings.HasPrefix(got, chosen+string(filepath.Separator)) || !f.session(other).GetScratch() {
		t.Fatalf("new session in %s, want under %s", got, chosen)
	}
	// A session started in a directory made before is still in none.
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: "ccccccccccccccccccccccccca", Cwd: before})
	if !f.session("ccccccccccccccccccccccccca").GetScratch() {
		t.Fatal("a directory under the earlier root is no longer the Node's own")
	}
	var row apppb.Scratch
	if err := proto.Unmarshal(f.rows("scratch")["scratch"], &row); err != nil || row.GetPath() != chosen || len(row.GetEarlier()) != 1 {
		t.Fatalf("published %v %v", &row, err)
	}
	// Earlier roots are bounded.
	for range maxEarlierScratch + 4 {
		f.must("node.setScratch", &apppb.SetScratch{Path: realDir(t.TempDir())})
	}
	if err := proto.Unmarshal(f.rows("scratch")["scratch"], &row); err != nil || len(row.GetEarlier()) != maxEarlierScratch {
		t.Fatalf("earlier roots: %d", len(row.GetEarlier()))
	}
}

// A place no client chose follows the Node's default when it changes, and
// the directories made under the one before stay the Node's own.
func TestUnchosenScratchFollowsTheDefault(t *testing.T) {
	f := newScratchFixture(t, realDir(t.TempDir()))
	old := realDir(t.TempDir())
	made := filepath.Join(old, "2026-11-01", "k7m2xq9a")
	if err := os.MkdirAll(made, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putScratch(tx, &apppb.Scratch{Path: old})
	}); err != nil {
		t.Fatal(err)
	}
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid})
	if got := f.session(sid).GetCwd(); !strings.HasPrefix(got, f.app.Scratch+string(filepath.Separator)) {
		t.Fatalf("new session in %s, want under %s", got, f.app.Scratch)
	}
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: other, Cwd: made})
	if !f.session(other).GetScratch() {
		t.Fatal("a directory under the earlier default is no longer the Node's own")
	}
}
