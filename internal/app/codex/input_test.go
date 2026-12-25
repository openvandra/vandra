package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestInputGivesImagesAndNamesOtherFiles(t *testing.T) {
	shot := app.File{Name: "shot.png", MediaType: "image/png", Path: "/u/shot.png"}
	notes := app.File{Name: "notes.pdf", MediaType: "application/pdf", Path: "/u/notes.pdf"}
	got := input(app.Prompt{Text: "look", Files: []app.File{shot, notes}}, nil)
	want := []any{
		map[string]any{"type": "localImage", "path": "/u/shot.png"},
		map[string]any{"type": "text", "text": "look\n\n[Attached: /u/notes.pdf]", "text_elements": []any{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("input %v", got)
	}
	if got := input(app.Prompt{Files: []app.File{shot}}, nil); len(got) != 1 {
		t.Fatalf("an image alone: %v", got)
	}
	if got := input(app.Prompt{}, nil); len(got) != 1 {
		t.Fatalf("nothing: %v", got)
	}
}

func TestInputExpandsOnlyAnEnabledLeadingSkill(t *testing.T) {
	disabled := skill("disabled", "user")
	disabled.Enabled = false
	skills := []nativeSkill{skill("name", "repo"), disabled}
	for _, tc := range []struct {
		text  string
		skill bool
		rest  string
	}{
		{"/name rest", true, "rest"},
		{"/name\t \nrest  ", true, "rest  "},
		{"/name\u2003rest", true, "rest"},
		{"/name", true, ""},
		{"/name \t", true, ""},
		{"/unknown rest", false, "/unknown rest"},
		{"/namex", false, "/namex"},
		{"/name/rest", false, "/name/rest"},
		{"/disabled rest", false, "/disabled rest"},
		{"name rest", false, "name rest"},
		{" /name rest", false, " /name rest"},
		{"say /name rest", false, "say /name rest"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			var want []any
			if tc.skill {
				want = append(want, map[string]any{"type": "skill", "name": "name", "path": "/skills/name/SKILL.md"})
			}
			if tc.rest != "" || len(want) == 0 {
				want = append(want, map[string]any{"type": "text", "text": tc.rest, "text_elements": []any{}})
			}
			if got := input(app.Prompt{Text: tc.text}, skills); !reflect.DeepEqual(got, want) {
				t.Fatalf("input %v, want %v", got, want)
			}
		})
	}
}

func TestSkillInputKeepsImagesAndOtherFiles(t *testing.T) {
	shot := app.File{MediaType: "image/png", Path: "/u/shot.png"}
	notes := app.File{MediaType: "text/plain", Path: "/u/notes.txt"}
	skills := []nativeSkill{skill("name", "repo")}
	p := app.Prompt{Text: "/name", Files: []app.File{shot, notes}}
	want := []any{
		map[string]any{"type": "localImage", "path": shot.Path},
		map[string]any{"type": "skill", "name": "name", "path": "/skills/name/SKILL.md"},
		map[string]any{"type": "text", "text": "[Attached: /u/notes.txt]", "text_elements": []any{}},
	}
	if got := input(p, skills); !reflect.DeepEqual(got, want) {
		t.Fatalf("input %v, want %v", got, want)
	}
	p.Files = []app.File{shot}
	if got := input(p, skills); !reflect.DeepEqual(got, want[:2]) {
		t.Fatalf("image and skill: %v", got)
	}
}

func TestUserMessagesShowTheirImages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(path, []byte("file bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	content, _ := json.Marshal([]map[string]any{
		{"type": "local_image", "path": path},
		{"type": "localImage", "path": "relative.png"},
		{"type": "localImage", "path": "/no/such.png"},
		{"type": "image", "url": "data:image/png;base64,aGk="},
		{"type": "image", "url": "https://example.com/x.png"},
		{"type": "text", "text": "look"},
	})
	u := userMessage("u1", content).GetUser()
	var got []string
	for _, im := range u.GetImages() {
		got = append(got, string(im.GetData()))
	}
	if u.GetText() != "look" || !reflect.DeepEqual(got, []string{"file bytes", "hi"}) {
		t.Fatalf("text %q, images %q", u.GetText(), got)
	}
}

func TestUserMessagesShowTheSkillAskedFor(t *testing.T) {
	for _, tc := range []struct {
		parts []map[string]any
		want  string
	}{
		{[]map[string]any{{"type": "skill", "name": "review", "path": "/s/review/SKILL.md"}, {"type": "text", "text": "the diff"}}, "/review the diff"},
		{[]map[string]any{{"type": "skill", "name": "review", "path": "/s/review/SKILL.md"}}, "/review"},
	} {
		content, _ := json.Marshal(tc.parts)
		if got := userMessage("u1", content).GetUser().GetText(); got != tc.want {
			t.Fatalf("text %q, want %q", got, tc.want)
		}
	}
}

func TestImagesSitInTheTextAndAreReadBackThere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(path, []byte("file bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	skills := []nativeSkill{skill("review", "repo")}
	text := "/review this diff"
	shot := app.File{Name: "shot.png", MediaType: "image/png", Path: path, At: len("/review this ")}
	in := input(app.Prompt{Text: text, Files: []app.File{shot}}, skills)
	want := []any{
		map[string]any{"type": "skill", "name": "review", "path": "/skills/review/SKILL.md"},
		map[string]any{"type": "text", "text": "this ", "text_elements": []any{}},
		map[string]any{"type": "localImage", "path": path},
		map[string]any{"type": "text", "text": "diff", "text_elements": []any{}},
	}
	if !reflect.DeepEqual(in, want) {
		t.Fatalf("input %v, want %v", in, want)
	}
	content, _ := json.Marshal(in)
	u := userMessage("u1", content).GetUser()
	if u.GetText() != text || len(u.GetImages()) != 1 || u.GetImages()[0].GetAt() != uint32(shot.At) {
		t.Fatalf("read back %q at %v", u.GetText(), u.GetImages())
	}
}
