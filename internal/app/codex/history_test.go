package codex

import (
	"fmt"
	"github.com/openvandra/vandra/internal/app"
	"strings"
	"testing"
)

func TestHistoryListsThreads(t *testing.T) {
	a, s := newServer(t)
	past, err := a.History(ctx(t), 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range past {
		got = append(got, fmt.Sprintf("%s %s %q %d %s", p.Native, p.Cwd, p.Title, p.Updated.Unix(), p.Branch))
	}
	if want := `t1 /w "hello" 100 topic|t2 /v "Named" 90 |t3 /w "" 70 `; strings.Join(got, "|") != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// Subagents' threads are left out; every provider's are in.
	if l := s.lists[0]; fmt.Sprint(l["sourceKinds"]) != "[cli vscode exec appServer]" || fmt.Sprint(l["modelProviders"]) != "[]" {
		t.Fatalf("listed with %v", l)
	}
	if past, err := a.History(ctx(t), 1); err != nil || len(past) != 1 || len(s.lists) != 3 || s.lists[2]["limit"] != float64(1) {
		t.Fatalf("limited: %v, %v, %v", past, err, s.lists)
	}
}

func TestForkStartsFromTheOriginal(t *testing.T) {
	a, s := newServer(t)
	fork := session
	fork.ForkFrom = "orig"
	r := &recorder{}
	if err := a.Turn(ctx(t), fork, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.bound) != 1 || r.bound[0] != "fork-of-orig" {
		t.Fatalf("bound %q", r.bound)
	}
	// Once bound, the fork resumes as itself.
	fork.Native = r.bound[0]
	a.Close()
	if err := a.Turn(ctx(t), fork, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(s.methods, ","); got != "initialize,account/read,config/read,thread/read,thread/fork,skills/list,config/read,turn/start,initialize,account/read,config/read,thread/read,thread/resume,skills/list,config/read,turn/start" {
		t.Fatalf("methods %s", got)
	}
}
