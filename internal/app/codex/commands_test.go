package codex

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func skill(name, scope string) nativeSkill {
	return nativeSkill{Name: name, Scope: scope, Enabled: true, Path: "/skills/" + name + "/SKILL.md", Description: "Full " + name}
}

func TestCommandsMapEnabledSessionIndependentSkills(t *testing.T) {
	a, s := newServer(t)
	first, second := skill("first", "user"), skill("second", "system")
	first.Interface.ShortDescription, first.ShortDescription = "Interface first", "Short first"
	second.ShortDescription = "Short second"
	disabled := skill("disabled", "admin")
	disabled.Enabled = false
	s.skills = []nativeSkill{first, skill("repo", "repo"), second, disabled,
		skill("", "user"), skill("bad name", "user"), skill("bad\tname", "user"), skill("bad\u2003name", "user"), skill("third", "admin")}
	got, err := a.Commands(ctx(t))
	want := []*apppb.Command{{Name: "first", Description: "Interface first"}, {Name: "second", Description: "Short second"}, {Name: "third", Description: "Full third"}}
	if err != nil || jsonOf(got) != jsonOf(want) {
		t.Fatalf("commands %s, %v", jsonOf(got), err)
	}
	if len(s.skillLists) != 1 || jsonOf(s.skillLists[0]) != jsonOf(map[string]any{"cwds": []string{a.Home}}) {
		t.Fatalf("listed with %v", s.skillLists)
	}
}

func TestCommandsBoundSkills(t *testing.T) {
	a, s := newServer(t)
	s.skills = slices.Repeat([]nativeSkill{skill("one", "user")}, maxSkills)
	s.skills = append(s.skills, skill("beyond", "user"))
	got, err := a.Commands(ctx(t))
	if err != nil || len(got) != maxSkills || got[len(got)-1].GetName() != "one" {
		t.Fatalf("got %d commands, %v", len(got), err)
	}
}

func TestCommandsReturnListFailure(t *testing.T) {
	a, s := newServer(t)
	s.skillsError = &rpcError{Code: -1, Message: "skills unavailable"}
	if _, err := a.Commands(ctx(t)); err == nil {
		t.Fatal("failed list succeeded")
	}
}

func TestTurnReportsSkillsAndSendsSkillInput(t *testing.T) {
	a, s := newServer(t)
	s.skills = []nativeSkill{skill("name", "repo"), skill("global", "user")}
	r := &recorder{}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "/name hi"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.commands) != 1 || jsonOf(r.commands[0]) != jsonOf(skillCommands(s.skills)) {
		t.Fatalf("commands %v", r.commands)
	}
	if len(s.skillLists) != 1 || jsonOf(s.skillLists[0]) != `{"cwds":["/w"]}` {
		t.Fatalf("listed with %v", s.skillLists)
	}
	want := []any{map[string]any{"type": "skill", "name": "name", "path": "/skills/name/SKILL.md"},
		map[string]any{"type": "text", "text": "hi", "text_elements": []any{}}}
	if jsonOf(s.turns[0]["input"]) != jsonOf(want) {
		t.Fatalf("input %s", jsonOf(s.turns[0]["input"]))
	}
}

func TestTurnRefreshesSkillsWhenChanged(t *testing.T) {
	a, s := newServer(t)
	s.skills = []nativeSkill{skill("old", "repo")}
	errc, r := startHanging(t, a, "hang")
	s.mu.Lock()
	s.skills = []nativeSkill{skill("new", "repo")}
	s.mu.Unlock()
	s.send(map[string]any{"method": "skills/changed", "params": map[string]any{}})
	waitFor(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.commands) == 2
	})
	s.mu.Lock()
	s.skillsError = &rpcError{Code: -1, Message: "skills unavailable"}
	s.mu.Unlock()
	s.send(map[string]any{"method": "skills/changed", "params": map[string]any{}})
	waitFor(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.skillLists) == 3
	})
	s.done("turn-1", "completed", "")
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if len(r.commands) != 2 || r.commands[0][0].GetName() != "old" || r.commands[1][0].GetName() != "new" {
		t.Fatalf("commands %v", r.commands)
	}
	if len(s.skillLists) != 3 {
		t.Fatalf("listed with %v", s.skillLists)
	}
	for _, params := range s.skillLists {
		if jsonOf(params) != `{"cwds":["/w"]}` {
			t.Fatalf("listed with %v", params)
		}
	}
}

func TestTurnSurvivesSkillListFailure(t *testing.T) {
	a, s := newServer(t)
	s.skillsError = &rpcError{Code: -1, Message: "skills unavailable"}
	r := &recorder{}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "/name hi"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.commands) != 0 {
		t.Fatalf("commands reported after failed list: %v", r.commands)
	}
	if got := s.turns[0]["input"]; jsonOf(got) != jsonOf(input(app.Prompt{Text: "/name hi"}, nil)) {
		t.Fatalf("input %v", got)
	}
}

func TestCommandsOutputFailureStopsTurn(t *testing.T) {
	a, s := newServer(t)
	failure := errors.New("store full")
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "hi"}, &recorder{failCommands: failure}); !errors.Is(err, failure) {
		t.Fatalf("got %v", err)
	}
	if slices.Contains(methodsAfter(s, 0), "turn/start") {
		t.Fatal("turn started after output failed")
	}
}

func TestSkillChangesReachEverySubscriberWithBoundedBacklogs(t *testing.T) {
	a, _ := newServer(t)
	r, err := a.connect(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	first, stopFirst := r.subscribe("first", "")
	defer stopFirst()
	second, stopSecond := r.subscribe("second", "")
	defer stopSecond()
	changed := message{Method: "skills/changed"}
	r.route(changed)
	if !reflect.DeepEqual(<-first, changed) || !reflect.DeepEqual(<-second, changed) {
		t.Fatal("change not broadcast")
	}
	for range maxThreadBacklog {
		r.route(message{Method: "item/started", Params: []byte(`{"threadId":"first"}`)})
	}
	r.route(changed)
	if got := <-second; got.Method != "skills/changed" {
		t.Fatalf("other subscriber got %v", got)
	}
	for range maxThreadBacklog {
		<-first
	}
	if _, ok := <-first; ok {
		t.Fatal("overflowing subscriber stayed open")
	}
}
