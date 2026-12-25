package acpagent

import (
	"bufio"
	"os"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/fakeacp"
)

// A compaction by the agent's command shows as one, live and kept, takes
// no level, and leaves how full the context is unknown.
func TestACompactionShowsAsOneAndForgetsTheContext(t *testing.T) {
	a := fake(t, fakeacp.Options{})
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
	out := &output{}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "hello"}, out); err != nil {
		t.Fatal(err)
	}
	s.Native = out.bound
	if err := a.CompactWith(ctx(t), app.SessionRef{ID: "v1", Cwd: s.Cwd}, &output{}, "/compact"); err == nil {
		t.Fatal("compacted a session the agent has not begun")
	}
	out = &output{}
	if err := a.CompactWith(ctx(t), s, out, "/compact"); err != nil {
		t.Fatal(err)
	}
	if out.applied {
		t.Fatal("a compaction took the session's level")
	}
	got := items(t, a, s)
	if sum := summary(got); !strings.HasSuffix(sum, "usage | thought:Thinking | agent:Heard: /compact | compaction | usage") {
		t.Fatalf("transcript %s", sum)
	}
	var kept string
	for _, it := range got {
		if it.GetCompaction() != nil {
			kept = it.Id
		}
	}
	if live := liveOf(out); len(live) == 0 || live[0].GetCompaction() == nil || live[0].Id != kept {
		t.Fatalf("live %v, kept %q", live, kept)
	}
	f, err := os.Open(a.Transcript(s).Path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var last []app.Usage
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if u := a.Meter().Line(sc.Bytes()); len(u) > 0 {
			last = u
		}
	}
	if len(last) != 1 || last[0].Context >= 0 || last[0].Tokens.Output == 0 {
		t.Fatalf("metered %+v", last)
	}
}
