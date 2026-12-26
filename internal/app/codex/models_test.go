package codex

import (
	"github.com/openvandra/vandra/internal/app"
	"testing"
)

func TestModelsListTheDefaultFirst(t *testing.T) {
	a, _ := newServer(t)
	models, err := a.Models(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range models {
		got = append(got, m.GetId()+":"+m.GetDescription()+":"+m.GetDefaultEffort()+":"+m.GetStandsFor())
	}
	if jsonOf(got) != `[":Configured:medium:Configured","preset::low:","configured::medium:"]` {
		t.Fatalf("models %s", jsonOf(got))
	}
}

// Every turn names its model and effort, since Codex keeps the last ones
// asked for: the default is asked for by name.
func TestTurnsNameTheirModelAndEffort(t *testing.T) {
	a, s := newServer(t)
	if _, err := a.Models(ctx(t)); err != nil {
		t.Fatal(err)
	}
	bound := session
	bound.Model, bound.Effort = "preset", "high"
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	bound.Native, bound.Model, bound.Effort = "thr-1", "", ""
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	bound.Model = "preset"
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, tu := range s.turns {
		got = append(got, jsonOf(tu["model"])+"/"+jsonOf(tu["effort"]))
	}
	if jsonOf(got) != jsonOf([]string{`"preset"/"high"`, `"configured"/"medium"`, `"preset"/"low"`}) {
		t.Fatalf("turns asked %s", jsonOf(got))
	}
}
